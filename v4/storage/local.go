package storage

import (
    "context"
    "crypto/rand"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "io"
    "io/fs"
    "math"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "syscall"
    "time"
    "unicode"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/container/runtime"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/entitytag"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    "github.com/precision-soft/melody/v4/logging"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

/* LocalStorageConfig configures the sweep of the temporary objects a crash mid-write leaves; the zero value is the framework's. */
type LocalStorageConfig struct {
    /* TemporaryStaleAge is the age past which a later Put in the same directory sweeps a leftover temporary object. */
    TemporaryStaleAge bound.Duration

    /* SweepBatchSize is how many names of a key's directory the sweep reads at a time; 256 when left out, at least 1, unlimited refused since a batch is held in memory. */
    SweepBatchSize bound.Count

    /* MaxSweptDirectories is how many directories' last sweep time the storage remembers. */
    MaxSweptDirectories bound.Count

    /* FileMode is the creation mode of every object and its metadata object, which the process umask narrows: DefaultLocalStorageFileMode when left out; permission bits only, the owner's read and write required. */
    FileMode os.FileMode

    /* DirectoryMode is the creation mode of the base directory and every missing directory of a key, which the process umask narrows: DefaultLocalStorageDirectoryMode when left out; permission bits only, the owner's read, write and search required. */
    DirectoryMode os.FileMode

    /* LockWaitTimeout is how long a Put or a Delete waits for the lock file of its key another process holds. */
    LockWaitTimeout bound.Duration
}

const (
    /* DefaultLocalStorageFileMode is the permission of a stored object when LocalStorageConfig.FileMode is left out. */
    DefaultLocalStorageFileMode os.FileMode = 0o640
    /* DefaultLocalStorageDirectoryMode is the permission of a created storage directory when LocalStorageConfig.DirectoryMode is left out. */
    DefaultLocalStorageDirectoryMode os.FileMode = 0o750
)

var localStorageTemporaryStaleAgeRule = bound.Rule[time.Duration]{
    Name:              "LocalStorageConfig.TemporaryStaleAge",
    Default:           storageTemporaryStaleAge,
    Minimum:           bound.TtlMinimum,
    UnlimitedAdmitted: true,
}

var localStorageMaxSweptDirectoriesRule = bound.Rule[int]{
    Name:    "LocalStorageConfig.MaxSweptDirectories",
    Default: storageMaxSweptDirectories,
    Minimum: 1,
}

var localStorageLockWaitTimeoutRule = bound.Rule[time.Duration]{
    Name:    "LocalStorageConfig.LockWaitTimeout",
    Default: 5 * time.Second,
    Minimum: 0,
}

var localStorageSweepBatchSizeRule = bound.Rule[int]{
    Name:    "LocalStorageConfig.SweepBatchSize",
    Default: storageSweepBatchSize,
    Minimum: 1,
}

/* NewLocalStorage stores the objects under baseDirectory, refusing at construction a path that cannot hold them. */
func NewLocalStorage(baseDirectory string, config LocalStorageConfig) *LocalStorage {
    if "" == baseDirectory {
        exception.Panic(exception.NewError("local storage base directory is empty", nil, nil))
    }

    temporaryStaleAge, temporaryStaleAgeErr := bound.Resolve(config.TemporaryStaleAge, localStorageTemporaryStaleAgeRule)
    if nil != temporaryStaleAgeErr {
        exception.Panic(exception.FromError(temporaryStaleAgeErr))
    }

    sweepBatchSize, sweepBatchSizeErr := bound.Resolve(config.SweepBatchSize, localStorageSweepBatchSizeRule)
    if nil != sweepBatchSizeErr {
        exception.Panic(exception.FromError(sweepBatchSizeErr))
    }

    maxSweptDirectories, maxSweptDirectoriesErr := bound.Resolve(config.MaxSweptDirectories, localStorageMaxSweptDirectoriesRule)
    if nil != maxSweptDirectoriesErr {
        exception.Panic(exception.FromError(maxSweptDirectoriesErr))
    }

    lockWaitTimeout, lockWaitTimeoutErr := bound.Resolve(config.LockWaitTimeout, localStorageLockWaitTimeoutRule)
    if nil != lockWaitTimeoutErr {
        exception.Panic(exception.FromError(lockWaitTimeoutErr))
    }

    fileMode, fileModeErr := internal.ResolveCreationMode(config.FileMode, DefaultLocalStorageFileMode, internal.JournalFileModeFloor, internal.FileModeRefusal, "LocalStorageConfig.FileMode")
    if nil != fileModeErr {
        exception.Panic(exception.FromError(fileModeErr))
    }

    directoryMode, directoryModeErr := internal.ResolveCreationMode(config.DirectoryMode, DefaultLocalStorageDirectoryMode, internal.JournalDirectoryModeFloor, internal.DirectoryModeRefusal, "LocalStorageConfig.DirectoryMode")
    if nil != directoryModeErr {
        exception.Panic(exception.FromError(directoryModeErr))
    }

    cleanBaseDirectory := filepath.Clean(baseDirectory)

    if mkdirErr := os.MkdirAll(cleanBaseDirectory, directoryMode); nil != mkdirErr {
        exception.Panic(
            exception.NewError(
                "could not create the storage base directory",
                exceptioncontract.Context{"baseDirectory": cleanBaseDirectory},
                mkdirErr,
            ),
        )
    }

    /* no root is kept: a held one would keep reading a directory replaced while the process runs */
    root, rootErr := openStorageBaseDirectory(cleanBaseDirectory)
    if nil != rootErr {
        exception.Panic(
            exception.NewError(
                "could not open the storage base directory",
                exceptioncontract.Context{"baseDirectory": cleanBaseDirectory},
                rootErr,
            ),
        )
    }
    _ = root.Close()

    return &LocalStorage{
        baseDirectory:       cleanBaseDirectory,
        temporaryStaleAge:   temporaryStaleAge,
        sweepBatchSize:      sweepBatchSize.Value,
        maxSweptDirectories: maxSweptDirectories.Value,
        sweptAt:             make(map[string]time.Time),
        fileMode:            fileMode,
        directoryMode:       directoryMode,
        keyLocks:            make(map[string]*storageKeyLock),
        lockWaitTimeout:     lockWaitTimeout.Value,
    }
}

/* LocalStorage stores each object as a file under its base directory, its content type in a metadata object beside it. */
type LocalStorage struct {
    baseDirectory       string
    temporaryStaleAge   bound.Resolved[time.Duration]
    sweepBatchSize      int
    fileMode            os.FileMode
    directoryMode       os.FileMode
    maxSweptDirectories int
    sweptAtMutex        sync.Mutex
    sweptAt             map[string]time.Time
    keyLocksMutex       sync.Mutex
    keyLocks            map[string]*storageKeyLock
    lockWaitTimeout     time.Duration
}

type storageKeyLock struct {
    mutex   sync.Mutex
    holders int
}

/* lockKey serializes the writers of one key within the process */
func (instance *LocalStorage) lockKey(relativeKey string) func() {
    instance.keyLocksMutex.Lock()
    keyLock, held := instance.keyLocks[relativeKey]
    if false == held {
        keyLock = &storageKeyLock{}
        instance.keyLocks[relativeKey] = keyLock
    }
    keyLock.holders++
    instance.keyLocksMutex.Unlock()

    keyLock.mutex.Lock()

    return func() {
        keyLock.mutex.Unlock()

        instance.keyLocksMutex.Lock()
        keyLock.holders--
        if 0 == keyLock.holders {
            delete(instance.keyLocks, relativeKey)
        }
        instance.keyLocksMutex.Unlock()
    }
}

/* ErrLocalStorageKeyLocked is the refusal of a Put or a Delete whose key's lock file another process still held once LocalStorageConfig.LockWaitTimeout lapsed. */
var ErrLocalStorageKeyLocked = errors.New("the storage key is locked by another process")

/* the first retry of a busy key lock and the ceiling its doubling stops at */
const (
    storageKeyLockFirstRetry = 10 * time.Millisecond

    storageKeyLockMaxRetry = 250 * time.Millisecond

    storageKeyLockMaxReleasedRetries = 16
)

/* storageKeyLockContextEnded marks the wait the runtime's context ended, whatever cause the context carries, so the doors answer it as it is */
type storageKeyLockContextEnded struct {
    err error
}

func (instance storageKeyLockContextEnded) Error() string {
    return instance.err.Error()
}

func (instance storageKeyLockContextEnded) Unwrap() error {
    return instance.err
}

func storageKeyLockWaitEnded(lockErr error) bool {
    var contextEnded storageKeyLockContextEnded

    return true == errors.Is(lockErr, ErrLocalStorageKeyLocked) || true == errors.As(lockErr, &contextEnded)
}

/* storageSpaceExhausted reports a write refused for want of space or of quota */
func storageSpaceExhausted(err error) bool {
    return true == errors.Is(err, syscall.ENOSPC) || true == errors.Is(err, syscall.EDQUOT)
}

/* a refused open of the lock file is answered as it is, so a caller reads an absent directory; a removal whose lock file cannot be created for want of space or quota runs under the process's own lock, since it is what frees the space */
func (instance *LocalStorage) withKeyLock(ctx context.Context, root *os.Root, relativeKey string, key string, removal bool, critical func()) error {
    unlockKey := instance.lockKey(relativeKey)
    defer unlockKey()

    lockFile, lockErr := instance.lockKeyFile(ctx, root, relativeKey, key)
    if nil != lockErr {
        if false == removal || false == storageSpaceExhausted(lockErr) {
            return lockErr
        }

        lockFile = nil
    }
    defer releaseStorageKeyLockFile(root, relativeKey, lockFile)

    critical()

    return nil
}

/* a lock taken on a file another holder removed meanwhile is dropped and taken again; the wait for a held one ends with the runtime's context */
func (instance *LocalStorage) lockKeyFile(ctx context.Context, root *os.Root, relativeKey string, key string) (*os.File, error) {
    if false == internal.ExclusiveFileLockSupported {
        return nil, nil
    }

    lockKey := storageLockKey(relativeKey)
    deadline := time.Now().Add(instance.lockWaitTimeout)
    retry := storageKeyLockFirstRetry
    releasedRetries := 0

    for {
        lockFile, openErr := openStorageKeyLockFile(root, lockKey, instance.fileMode)
        if nil != openErr {
            return nil, openErr
        }

        lockErr := internal.TryExclusiveLockOfOpenFile(lockFile)
        if nil == lockErr {
            if true == storageLockFileStillNamed(root, lockKey, lockFile) {
                return lockFile, nil
            }

            _ = lockFile.Close()
            continue
        }

        busy := errors.Is(lockErr, internal.ErrExclusiveFileLockBusy)
        if true == busy {
            storageKeyLockBusyObserved()
        }

        /* a holder releasing it and a sweep probing it both remove the file before they let it go, so a busy lock on a file its name does not reach is no holder to wait for */
        if true == busy && storageKeyLockMaxReleasedRetries > releasedRetries && false == storageLockFileStillNamed(root, lockKey, lockFile) {
            _ = lockFile.Close()
            releasedRetries++
            continue
        }

        _ = lockFile.Close()

        if false == busy {
            return nil, lockErr
        }

        remaining := time.Until(deadline)
        if 0 >= remaining {
            return nil, exception.NewError(
                ErrLocalStorageKeyLocked.Error(),
                exceptioncontract.Context{"key": diagnosticStorageKey(key), "field": "LocalStorageConfig.LockWaitTimeout", "waited": instance.lockWaitTimeout.String()},
                ErrLocalStorageKeyLocked,
            )
        }

        wait := time.NewTimer(min(retry, remaining))
        select {
        case <-ctx.Done():
            wait.Stop()

            return nil, storageKeyLockContextEnded{err: exception.NewError(
                "the wait for the storage key lock ended with the runtime's context",
                exceptioncontract.Context{"key": diagnosticStorageKey(key), "field": "LocalStorageConfig.LockWaitTimeout"},
                context.Cause(ctx),
            )}
        case <-wait.C:
        }

        retry = min(2*retry, storageKeyLockMaxRetry)
    }
}

/* openStorageKeyLockFile opens the lock file for writing, as an exclusive flock emulated over NFS needs, and read-only only when the file refuses a write, another account sharing the base directory having created it; a test replaces it to fail */
var openStorageKeyLockFile = func(root *os.Root, lockKey string, fileMode os.FileMode) (*os.File, error) {
    lockFile, openErr := root.OpenFile(lockKey, os.O_CREATE|os.O_RDWR, fileMode)
    if nil == openErr || false == errors.Is(openErr, fs.ErrPermission) {
        return lockFile, openErr
    }

    return root.OpenFile(lockKey, os.O_CREATE|os.O_RDONLY, fileMode)
}

/* storageKeyLockBusyObserved runs when a lock file answered busy; a test replaces it to release the lock between the two */
var storageKeyLockBusyObserved = func() {}

func storageLockFileStillNamed(root *os.Root, lockKey string, lockFile *os.File) bool {
    heldInfo, heldErr := lockFile.Stat()
    if nil != heldErr {
        return false
    }

    namedInfo, namedErr := root.Lstat(lockKey)
    if nil != namedErr {
        return false
    }

    return os.SameFile(heldInfo, namedInfo)
}

/* removed while held, so a waiter that opened it locks a fresh file */
func releaseStorageKeyLockFile(root *os.Root, relativeKey string, lockFile *os.File) {
    if nil == lockFile {
        return
    }

    _ = root.Remove(storageLockKey(relativeKey))
    _ = lockFile.Close()
}

func (instance *LocalStorage) Put(
    runtimeInstance containercontract.Runtime,
    key string,
    reader io.Reader,
    size int64,
    options storagecontract.PutOptions,
) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "storage.LocalStorage.Put"); nil != refuseErr {
        return refuseErr
    }

    relativeKey, keyErr := storageRelativeKey(key)
    if nil != keyErr {
        return keyErr
    }

    /* refused before anything is created, so a nil reader leaves neither a temporary object nor a directory behind */
    if true == exception.IsNil(reader) {
        return exception.NewError("storage payload reader is nil", map[string]any{"key": diagnosticStorageKey(key)}, nil)
    }

    if contentTypeErr := refuseStorageContentTypeTooLong(key, options.ContentType); nil != contentTypeErr {
        return contentTypeErr
    }

    /* the base directory is created again if it was removed after the construction; os.OpenRoot then confines every key operation to it, each path component checked against symlink escape */
    if mkdirErr := os.MkdirAll(instance.baseDirectory, instance.directoryMode); nil != mkdirErr {
        return exception.NewError("could not create the storage directory", map[string]any{"key": diagnosticStorageKey(key)}, mkdirErr)
    }

    root, rootErr := os.OpenRoot(instance.baseDirectory)
    if nil != rootErr {
        return exception.NewError("could not open the storage base directory", map[string]any{"key": diagnosticStorageKey(key)}, rootErr)
    }
    defer root.Close()

    directory := filepath.Dir(relativeKey)
    if mkdirErr := instance.createKeyDirectory(root, directory); nil != mkdirErr {
        return exception.NewError("could not create the storage object's directory", map[string]any{"key": diagnosticStorageKey(key), "directory": directory}, mkdirErr)
    }

    if info, lstatErr := root.Lstat(relativeKey); nil == lstatErr {
        /* a key whose leaf is an existing symlink is refused rather than replaced by the rename below */
        if 0 != info.Mode()&os.ModeSymlink {
            return exception.NewError("storage key resolves to a symlink", map[string]any{"key": diagnosticStorageKey(key)}, nil)
        }

        if true == info.IsDir() {
            return exception.NewError("storage key resolves to a directory", map[string]any{"key": diagnosticStorageKey(key)}, storagecontract.ErrKeyIsDirectory)
        }
    }

    /* written to a temporary object and renamed over the key once flushed, so a failed write never destroys the stored object; the rename is atomic within the pinned root */
    writeStartedAt := time.Now()

    temporaryKey, file, createErr := createStorageTemporaryFile(root, relativeKey, instance.fileMode)
    /* a concurrent Delete may remove the directory it emptied between the MkdirAll and the create */
    if nil != createErr && true == os.IsNotExist(createErr) {
        if mkdirErr := instance.createKeyDirectory(root, directory); nil == mkdirErr {
            temporaryKey, file, createErr = createStorageTemporaryFile(root, relativeKey, instance.fileMode)
        }
    }
    if nil != createErr {
        removeEmptiedStorageDirectories(root, directory)
        return exception.NewError("could not create the storage object", map[string]any{"key": diagnosticStorageKey(key)}, createErr)
    }

    /* bounded one byte past the declared size, so a longer reader is refused without being written to its end */
    source := reader
    if 0 <= size && math.MaxInt64 > size {
        source = io.LimitReader(reader, size+1)
    }

    written, copyErr := io.Copy(file, source)
    if nil != copyErr {
        _ = file.Close()
        removeStorageTemporaryObject(root, temporaryKey)
        /* "copy", not "write": io.Copy answers one error for both sides, and the cause names which */
        return exception.NewError("could not copy the payload into the storage object", map[string]any{"key": diagnosticStorageKey(key)}, copyErr)
    }

    if 0 <= size && written != size {
        _ = file.Close()
        removeStorageTemporaryObject(root, temporaryKey)
        return exception.NewError(storagecontract.ErrDeclaredSizeMismatch.Error(), map[string]any{"key": diagnosticStorageKey(key), "declared": size, "written": written}, storagecontract.ErrDeclaredSizeMismatch)
    }

    if syncErr := file.Sync(); nil != syncErr {
        _ = file.Close()
        removeStorageTemporaryObject(root, temporaryKey)
        return exception.NewError("could not flush the storage object", map[string]any{"key": diagnosticStorageKey(key)}, syncErr)
    }

    /* read from the open file, so the content type is bound to the bytes this write flushed whatever happens to the name; the rename keeps the size and the modification time */
    temporaryInfo, temporaryStatErr := file.Stat()
    if nil != temporaryStatErr {
        _ = file.Close()
        removeStorageTemporaryObject(root, temporaryKey)
        return exception.NewError("could not stat the storage object", map[string]any{"key": diagnosticStorageKey(key)}, temporaryStatErr)
    }

    if closeErr := file.Close(); nil != closeErr {
        removeStorageTemporaryObject(root, temporaryKey)
        return exception.NewError("could not close the storage object", map[string]any{"key": diagnosticStorageKey(key)}, closeErr)
    }

    var renameErr error
    var metadataErr error
    lockErr := instance.withKeyLock(runtimeInstance.Context(), root, relativeKey, key, false, func() {
        if renameErr = root.Rename(temporaryKey, relativeKey); nil != renameErr {
            return
        }

        /* stored after the object, so a failed rename leaves the previous object and its type together */
        if "" == options.ContentType {
            _ = root.Remove(storageMetadataKey(relativeKey))
        } else {
            metadataErr = writeStorageMetadata(root, relativeKey, temporaryInfo, options.ContentType, instance.fileMode)
        }
    })
    if nil != lockErr {
        removeStorageTemporaryObject(root, temporaryKey)

        if true == storageKeyLockWaitEnded(lockErr) {
            return lockErr
        }

        return exception.NewError("could not lock the storage key", map[string]any{"key": diagnosticStorageKey(key)}, lockErr)
    }

    if nil != renameErr {
        removeStorageTemporaryObject(root, temporaryKey)

        /* a temporary gone before its rename was swept as stale by a concurrent Put or removed under it */
        if true == os.IsNotExist(renameErr) && false == instance.temporaryStaleAge.Unlimited && instance.temporaryStaleAge.Value <= time.Since(writeStartedAt) {
            return exception.NewError("could not store the storage object: its temp object was swept as stale while this write stalled", map[string]any{"key": diagnosticStorageKey(key), "staleAge": instance.temporaryStaleAge.Value.String()}, renameErr)
        }

        return exception.NewError("could not store the storage object", map[string]any{"key": diagnosticStorageKey(key)}, renameErr)
    }

    /* one flush of the directory makes both renames durable; the renames already stored the object, so a filesystem refusing the flush is journaled and the Put stands */
    if syncErr := flushStorageDirectory(root, directory); nil != syncErr {
        journalStorageDirectoryFlushFailure(runtimeInstance, key, directory, syncErr)
    }

    if nil != metadataErr {
        return exception.NewError("could not store the storage object's content type", map[string]any{"key": diagnosticStorageKey(key)}, errors.Join(storagecontract.ErrContentTypeNotStored, metadataErr))
    }

    if false == instance.temporaryStaleAge.Unlimited && true == instance.claimDirectorySweep(directory) {
        sweepStaleTemporaryObjects(root, directory, instance.temporaryStaleAge.Value, instance.sweepBatchSize)
    }

    return nil
}

/* the base directory itself always exists here */
func (instance *LocalStorage) createKeyDirectory(root *os.Root, directory string) error {
    if "." == directory {
        return nil
    }

    mkdirErr := root.MkdirAll(directory, instance.directoryMode)
    /* a concurrent Delete may remove a parent it emptied between two steps of the MkdirAll */
    if nil != mkdirErr && true == os.IsNotExist(mkdirErr) {
        mkdirErr = root.MkdirAll(directory, instance.directoryMode)
    }

    return mkdirErr
}

/* claimDirectorySweep answers whether this Put sweeps the directory, true at most once per TemporaryStaleAge per directory, so a directory of many objects is not read whole on every Put */
func (instance *LocalStorage) claimDirectorySweep(directory string) bool {
    instance.sweptAtMutex.Lock()
    defer instance.sweptAtMutex.Unlock()

    now := time.Now()
    if sweptAt, swept := instance.sweptAt[directory]; true == swept && instance.temporaryStaleAge.Value > now.Sub(sweptAt) {
        return false
    }

    if _, swept := instance.sweptAt[directory]; false == swept && instance.maxSweptDirectories <= len(instance.sweptAt) {
        for trackedDirectory, sweptAt := range instance.sweptAt {
            if instance.temporaryStaleAge.Value <= now.Sub(sweptAt) {
                delete(instance.sweptAt, trackedDirectory)
            }
        }

        if instance.maxSweptDirectories <= len(instance.sweptAt) {
            clear(instance.sweptAt)
        }
    }

    instance.sweptAt[directory] = now

    return true
}

func removeStorageTemporaryObject(root *os.Root, temporaryKey string) {
    _ = root.Remove(temporaryKey)
    removeEmptiedStorageDirectories(root, filepath.Dir(temporaryKey))
}

/* a directory holding only lock files nobody holds counts as empty */
func removeEmptiedStorageDirectories(root *os.Root, directory string) {
    for "." != directory && "/" != directory && "" != directory {
        if removeErr := root.Remove(directory); nil != removeErr {
            if false == removeFreeLockFilesOfLockOnlyDirectory(root, directory) {
                return
            }

            if retryErr := root.Remove(directory); nil != retryErr {
                return
            }
        }

        directory = filepath.Dir(directory)
    }
}

/* journalStorageDirectoryFlushFailure records an object persisted despite its directory flush failing, on the runtime's logger or the emergency logger when it has none */
func journalStorageDirectoryFlushFailure(runtimeInstance containercontract.Runtime, key string, directory string, flushErr error) {
    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        logger = logging.EmergencyLogger()
    }

    logger.Warning(
        "storage object persisted despite its directory flush failing; it may not survive a crash",
        exception.LogContext(flushErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"key": diagnosticStorageKey(key), "directory": directory}}),
    )
}

/* flushStorageDirectory is the directory flush Put runs after its renames; a test replaces it to fail */
var flushStorageDirectory = syncStorageDirectory

/* syncStorageDirectory flushes the directory's entries, so a rename into it survives a crash */
func syncStorageDirectory(root *os.Root, directory string) error {
    directoryFile, openErr := root.Open(directory)
    if nil != openErr {
        return openErr
    }
    defer directoryFile.Close()

    return directoryFile.Sync()
}

const storageTemporaryStaleAge = 1 * time.Hour

/* storageTemporaryObjectSuffix closes the name of every temporary object; the random part sits between the reserved prefix and it. */
const storageTemporaryObjectSuffix = ".tmp"

/* a hidden name carrying the digest of the key's leaf, so no ordinary key shares it */
func storageTemporaryPrefix(relativeKey string) string {
    digest := sha256.Sum256([]byte(filepath.Base(relativeKey)))

    return ".melody-storage-" + hex.EncodeToString(digest[:]) + "."
}

/* one pass over the directory, the price of cleaning up after a crash without a journal of the temporary objects */
func sweepStaleTemporaryObjects(root *os.Root, directory string, staleAge time.Duration, batchSize int) {
    directoryFile, openErr := root.Open(directory)
    if nil != openErr {
        return
    }
    defer directoryFile.Close()

    /* the directory is read in batches, each acted on before the next is read, so a directory of many objects costs one pass and no listing of it held in memory */
    for {
        names, readErr := directoryFile.Readdirnames(batchSize)

        for _, name := range names {
            if true == isStorageLockObjectName(name) {
                removeFreeStorageLockFile(root, filepath.Join(directory, name))
                continue
            }

            if false == isStorageTemporaryObjectName(name) {
                continue
            }

            candidate := filepath.Join(directory, name)

            info, statErr := root.Lstat(candidate)
            if nil != statErr || false == info.Mode().IsRegular() {
                continue
            }

            if staleAge > time.Since(info.ModTime()) {
                continue
            }

            _ = root.Remove(candidate)
        }

        if nil != readErr || 0 == len(names) {
            return
        }
    }
}

/* removeFreeLockFilesOfLockOnlyDirectory removes the free lock files of a directory whose first names read are all lock files, a crashed holder's file otherwise keeping an emptied directory forever, and answers whether it read only lock files */
func removeFreeLockFilesOfLockOnlyDirectory(root *os.Root, directory string) bool {
    directoryFile, openErr := root.Open(directory)
    if nil != openErr {
        return false
    }
    defer directoryFile.Close()

    names, _ := directoryFile.Readdirnames(storageLockOnlyDirectoryNames)
    if 0 == len(names) || storageLockOnlyDirectoryNames <= len(names) {
        return false
    }

    for _, name := range names {
        if false == isStorageLockObjectName(name) {
            return false
        }
    }

    for _, name := range names {
        removeFreeStorageLockFile(root, filepath.Join(directory, name))
    }

    return true
}

/* the names a directory that refused its removal is read for; one holding more is not emptied by a single removal */
const storageLockOnlyDirectoryNames = 64

/* openExistingStorageLockFile opens a lock file found on disk as openStorageKeyLockFile does, for writing first, without blocking on a file that is no regular one */
func openExistingStorageLockFile(root *os.Root, lockKey string) (*os.File, error) {
    lockFile, openErr := root.OpenFile(lockKey, os.O_RDWR|syscall.O_NONBLOCK, 0)
    if nil == openErr || false == errors.Is(openErr, fs.ErrPermission) {
        return lockFile, openErr
    }

    return root.OpenFile(lockKey, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

/* only while holding its lock, so a live holder's file is never removed under it */
func removeFreeStorageLockFile(root *os.Root, lockKey string) {
    if false == internal.ExclusiveFileLockSupported {
        return
    }

    lockFile, openErr := openExistingStorageLockFile(root, lockKey)
    if nil != openErr {
        return
    }
    defer lockFile.Close()

    if lockErr := internal.TryExclusiveLockOfOpenFile(lockFile); nil != lockErr {
        return
    }

    if true == storageLockFileStillNamed(root, lockKey, lockFile) {
        _ = root.Remove(lockKey)
    }
}

const storageMaxSweptDirectories = 4096

const storageSweepBatchSize = 256

/* isStorageTemporaryRandomPart matches exactly the sixteen lowercase hex characters createStorageTemporaryFile generates. */
func isStorageTemporaryRandomPart(randomPart string) bool {
    if 16 != len(randomPart) {
        return false
    }

    for _, character := range randomPart {
        if ('0' > character || '9' < character) && ('a' > character || 'f' < character) {
            return false
        }
    }

    return true
}

/* createStorageTemporaryFile creates a uniquely named temporary object beside the target, so the rename stays within the pinned root; O_EXCL never clobbers another writer's temporary or the live key. */
func createStorageTemporaryFile(root *os.Root, relativeKey string, fileMode os.FileMode) (string, *os.File, error) {
    directory := filepath.Dir(relativeKey)
    prefix := storageTemporaryPrefix(relativeKey)

    for attempt := 0; attempt < 10; attempt++ {
        suffix := make([]byte, 8)
        if _, randErr := rand.Read(suffix); nil != randErr {
            return "", nil, randErr
        }

        temporaryKey := filepath.Join(directory, prefix+hex.EncodeToString(suffix)+storageTemporaryObjectSuffix)

        file, openErr := root.OpenFile(temporaryKey, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
        if nil == openErr {
            return temporaryKey, file, nil
        }

        if false == os.IsExist(openErr) {
            return "", nil, openErr
        }
    }

    return "", nil, exception.NewError("could not allocate a unique storage temp object", nil, nil)
}

func (instance *LocalStorage) Get(
    runtimeInstance containercontract.Runtime,
    key string,
    options storagecontract.GetOptions,
) (storagecontract.Object, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "storage.LocalStorage.Get"); nil != refuseErr {
        return storagecontract.Object{}, refuseErr
    }

    relativeKey, keyErr := storageRelativeKey(key)
    if nil != keyErr {
        return storagecontract.Object{}, keyErr
    }

    if negativeErr := storagecontract.RefuseNegativeByteRange(options.Range); nil != negativeErr {
        return storagecontract.Object{}, negativeErr
    }

    root, rootErr := os.OpenRoot(instance.baseDirectory)
    if nil != rootErr {
        return storagecontract.Object{}, exception.NewError("could not open the storage object", map[string]any{"key": diagnosticStorageKey(key)}, storageAbsenceCause(rootErr))
    }
    defer root.Close()

    /* opened non-blocking, so a named pipe or a device under the key answers at once and is refused below; a blocking open of a pipe waits for a writer forever */
    file, openErr := root.OpenFile(relativeKey, os.O_RDONLY|syscall.O_NONBLOCK, 0)
    if nil != openErr {
        return storagecontract.Object{}, exception.NewError("could not open the storage object", map[string]any{"key": diagnosticStorageKey(key)}, storageAbsenceCause(openErr))
    }

    fileInfo, statErr := file.Stat()
    if nil != statErr {
        _ = file.Close()
        return storagecontract.Object{}, exception.NewError("could not open the storage object", map[string]any{"key": diagnosticStorageKey(key)}, statErr)
    }

    objectInfo, objectErr := localObjectInfo(root, relativeKey, key, fileInfo)
    if nil != objectErr {
        _ = file.Close()
        return storagecontract.Object{}, objectErr
    }

    offset, length, rangeErr := storagecontract.ResolveByteRange(options.Range, objectInfo.Size)
    if nil != rangeErr {
        _ = file.Close()
        return storagecontract.Object{}, rangeErr
    }

    if 0 == offset && objectInfo.Size == length {
        return storagecontract.Object{Body: file, Info: objectInfo}, nil
    }

    if _, seekErr := file.Seek(offset, io.SeekStart); nil != seekErr {
        _ = file.Close()
        return storagecontract.Object{}, exception.NewError("could not open the storage object", map[string]any{"key": diagnosticStorageKey(key)}, seekErr)
    }

    return storagecontract.Object{Body: localRangeBody{Reader: io.LimitReader(file, length), Closer: file}, Info: objectInfo}, nil
}

/* localRangeBody reads the range asked and closes the whole file */
type localRangeBody struct {
    io.Reader
    io.Closer
}

func (instance *LocalStorage) Stat(
    runtimeInstance containercontract.Runtime,
    key string,
    _ storagecontract.StatOptions,
) (storagecontract.ObjectInfo, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "storage.LocalStorage.Stat"); nil != refuseErr {
        return storagecontract.ObjectInfo{}, refuseErr
    }

    relativeKey, keyErr := storageRelativeKey(key)
    if nil != keyErr {
        return storagecontract.ObjectInfo{}, keyErr
    }

    root, rootErr := os.OpenRoot(instance.baseDirectory)
    if nil != rootErr {
        return storagecontract.ObjectInfo{}, exception.NewError("could not stat the storage object", map[string]any{"key": diagnosticStorageKey(key)}, storageAbsenceCause(rootErr))
    }
    defer root.Close()

    /* followed only inside the root, as Get opens it; the file is not opened, so a pipe is judged without waiting for a writer */
    fileInfo, statErr := root.Stat(relativeKey)
    if nil != statErr {
        return storagecontract.ObjectInfo{}, exception.NewError("could not stat the storage object", map[string]any{"key": diagnosticStorageKey(key)}, storageAbsenceCause(statErr))
    }

    return localObjectInfo(root, relativeKey, key, fileInfo)
}

/* localObjectInfo judges what Get and Stat found under the key, so the two doors cannot disagree on what an object is */
func localObjectInfo(root *os.Root, relativeKey string, key string, fileInfo os.FileInfo) (storagecontract.ObjectInfo, error) {
    if true == fileInfo.IsDir() {
        return storagecontract.ObjectInfo{}, exception.NewError("storage key resolves to a directory", map[string]any{"key": diagnosticStorageKey(key)}, storagecontract.ErrKeyIsDirectory)
    }

    if false == fileInfo.Mode().IsRegular() {
        return storagecontract.ObjectInfo{}, exception.NewError("storage key resolves to a file that is not a regular object", map[string]any{"key": diagnosticStorageKey(key)}, nil)
    }

    return storagecontract.ObjectInfo{
        Size:        fileInfo.Size(),
        ContentType: readStorageContentType(root, relativeKey, fileInfo),
        ModifiedAt:  fileInfo.ModTime(),
        EntityTag:   localEntityTag(fileInfo),
        Key:         key,
    }, nil
}

/* storageMetadataObjectSuffix closes the name of the metadata object that keeps a key's content type, in the reserved namespace of its temporary objects */
const storageMetadataObjectSuffix = "metadata"

/* storageMetadataMaximumBytes bounds what is read of a metadata object; one larger describes no write of this storage and reads as none */
const storageMetadataMaximumBytes = 4096

/* refuseStorageContentTypeTooLong refuses a content type whose metadata object could pass storageMetadataMaximumBytes, judged on the longest size and modification time an encoding can carry, so a content type admitted is always read back */
func refuseStorageContentTypeTooLong(key string, contentType string) error {
    encoded, encodeErr := encodeStorageMetadata(storageMetadata{ContentType: contentType, Size: math.MaxInt64, ModifiedAtUnixNano: math.MinInt64})
    if nil != encodeErr || storageMetadataMaximumBytes < len(encoded) {
        return exception.NewError(
            "the storage content type is too long to be stored",
            exceptioncontract.Context{
                "key":          diagnosticStorageKey(key),
                "field":        "PutOptions.ContentType",
                "length":       len(contentType),
                "maximumBytes": storageMetadataMaximumBytes,
            },
            encodeErr,
        )
    }

    return nil
}

type storageMetadata struct {
    ContentType        string `json:"contentType"`
    Size               int64  `json:"size"`
    ModifiedAtUnixNano int64  `json:"modifiedAtUnixNano"`
}

func encodeStorageMetadata(metadata storageMetadata) ([]byte, error) {
    return exactjson.EncodeMarked(metadata, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}

func storageMetadataKey(relativeKey string) string {
    return filepath.Join(filepath.Dir(relativeKey), storageTemporaryPrefix(relativeKey)+storageMetadataObjectSuffix)
}

/* in the reserved namespace of the temporary objects */
const storageLockObjectSuffix = "lock"

func storageLockKey(relativeKey string) string {
    return filepath.Join(filepath.Dir(relativeKey), storageTemporaryPrefix(relativeKey)+storageLockObjectSuffix)
}

/* writeStorageMetadata stores the content type bound to the size and the modification time of the object written, through a temporary of its own renamed over the metadata name */
func writeStorageMetadata(root *os.Root, relativeKey string, temporaryInfo os.FileInfo, contentType string, fileMode os.FileMode) error {
    encoded, encodeErr := encodeStorageMetadata(storageMetadata{ContentType: contentType, Size: temporaryInfo.Size(), ModifiedAtUnixNano: temporaryInfo.ModTime().UnixNano()})
    if nil != encodeErr {
        return encodeErr
    }

    metadataTemporaryKey, file, createErr := createStorageTemporaryFile(root, relativeKey, fileMode)
    if nil != createErr {
        return createErr
    }

    if _, writeErr := file.Write(encoded); nil != writeErr {
        _ = file.Close()
        _ = root.Remove(metadataTemporaryKey)
        return writeErr
    }

    if syncErr := file.Sync(); nil != syncErr {
        _ = file.Close()
        _ = root.Remove(metadataTemporaryKey)
        return syncErr
    }

    if closeErr := file.Close(); nil != closeErr {
        _ = root.Remove(metadataTemporaryKey)
        return closeErr
    }

    if renameErr := root.Rename(metadataTemporaryKey, storageMetadataKey(relativeKey)); nil != renameErr {
        _ = root.Remove(metadataTemporaryKey)
        return renameErr
    }

    return nil
}

/* honoured only when written for this object's size and modification time */
func readStorageContentType(root *os.Root, relativeKey string, fileInfo os.FileInfo) string {
    file, openErr := root.OpenFile(storageMetadataKey(relativeKey), os.O_RDONLY|syscall.O_NONBLOCK, 0)
    if nil != openErr {
        return ""
    }
    defer file.Close()

    metadataInfo, statErr := file.Stat()
    if nil != statErr || false == metadataInfo.Mode().IsRegular() {
        return ""
    }

    content, readErr := io.ReadAll(io.LimitReader(file, storageMetadataMaximumBytes+1))
    if nil != readErr || storageMetadataMaximumBytes < len(content) {
        return ""
    }

    var metadata storageMetadata
    /* a metadata object without the format marker, or with a key spelled in another case, describes no write of this storage: no earlier major kept one */
    if decodeErr := legacyv3.Decode(legacyv3.PayloadKindStorageMetadata, content, &metadata, nil, nil); nil != decodeErr {
        return ""
    }

    if fileInfo.Size() != metadata.Size || fileInfo.ModTime().UnixNano() != metadata.ModifiedAtUnixNano {
        return ""
    }

    return metadata.ContentType
}

/* localEntityTag is the tag the static file server gives a file of this size and modification time, without its quotes */
func localEntityTag(fileInfo os.FileInfo) string {
    return entitytag.OfSizeAndModificationTime(fileInfo.Size(), fileInfo.ModTime().UnixNano())
}

/* storageAbsenceCause carries ErrObjectNotFound beside an error that means the key names no object, and leaves every other error as it is */
func storageAbsenceCause(err error) error {
    if true == storageObjectAbsent(err) {
        return errors.Join(storagecontract.ErrObjectNotFound, err)
    }

    return err
}

func (instance *LocalStorage) Delete(
    runtimeInstance containercontract.Runtime,
    key string,
    _ storagecontract.DeleteOptions,
) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "storage.LocalStorage.Delete"); nil != refuseErr {
        return refuseErr
    }

    relativeKey, keyErr := storageRelativeKey(key)
    if nil != keyErr {
        return keyErr
    }

    root, rootErr := os.OpenRoot(instance.baseDirectory)
    if nil != rootErr {
        if true == os.IsNotExist(rootErr) {
            return nil
        }

        return exception.NewError("could not delete the storage object", map[string]any{"key": diagnosticStorageKey(key)}, rootErr)
    }
    defer root.Close()

    /* a directory is a prefix, not an object, and the leaf is read without following a symlink */
    info, lstatErr := root.Lstat(relativeKey)
    if nil == lstatErr && true == info.IsDir() {
        return exception.NewError("could not delete the storage object", map[string]any{"key": diagnosticStorageKey(key)}, storagecontract.ErrKeyIsDirectory)
    }

    /* a key that names neither an object nor a metadata object has nothing to remove, so no lock file is created for it */
    if true == storageObjectAbsent(lstatErr) {
        if _, metadataErr := root.Lstat(storageMetadataKey(relativeKey)); true == storageObjectAbsent(metadataErr) {
            return nil
        }
    }

    var removeErr error
    lockErr := instance.withKeyLock(runtimeInstance.Context(), root, relativeKey, key, true, func() {
        removeErr = root.Remove(relativeKey)
        if nil != removeErr && false == storageObjectAbsent(removeErr) {
            return
        }

        removeErr = nil
        _ = root.Remove(storageMetadataKey(relativeKey))
    })
    if nil != lockErr {
        /* the lock file cannot be created where the key's directory is missing or a file: no object is there */
        if true == storageObjectAbsent(lockErr) {
            return nil
        }

        if true == storageKeyLockWaitEnded(lockErr) {
            return lockErr
        }

        return exception.NewError("could not lock the storage key", map[string]any{"key": diagnosticStorageKey(key)}, lockErr)
    }

    if nil != removeErr {
        return exception.NewError("could not delete the storage object", map[string]any{"key": diagnosticStorageKey(key)}, removeErr)
    }

    removeEmptiedStorageDirectories(root, filepath.Dir(relativeKey))

    return nil
}

/* storageObjectAbsent reports an error that means the key names no object: nothing under that name, or a path that runs through a regular file, which locally cannot also be a prefix of other keys */
func storageObjectAbsent(err error) bool {
    return true == os.IsNotExist(err) || true == errors.Is(err, syscall.ENOTDIR)
}

func (instance *LocalStorage) PresignedUrl(
    runtimeInstance containercontract.Runtime,
    key string,
    options storagecontract.PresignOptions,
) (string, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "storage.LocalStorage.PresignedUrl"); nil != refuseErr {
        return "", refuseErr
    }

    return "", exception.NewError("presigned urls are not supported by local storage", map[string]any{"key": diagnosticStorageKey(key)}, storagecontract.ErrPresignUnsupported)
}

/* a ".." segment is refused rather than folded, which would cross an application isolating its callers by key prefix */
func storageRelativeKey(key string) (string, error) {
    normalized := strings.ReplaceAll(key, "\\", "/")

    if true == storageKeyCarriesParentSegment(normalized) {
        return "", exception.NewError("storage key carries a \"..\" segment", map[string]any{"key": diagnosticStorageKey(key)}, nil)
    }

    cleaned := strings.TrimPrefix(filepath.Clean("/"+normalized), "/")

    if "" == cleaned || "." == cleaned {
        return "", exception.NewError("storage key is empty or invalid", map[string]any{"key": diagnosticStorageKey(key)}, nil)
    }

    /* every segment is judged, not only the leaf: a directory spelled like a reserved name would sit where another key's temporary or metadata object is written, and fail every write of that key */
    for _, segment := range strings.Split(filepath.ToSlash(cleaned), "/") {
        /* a key spelled exactly like a temporary object would be swept by a later Put of the key whose digest it carries, so the reserved namespace is refused at every door */
        if true == isStorageTemporaryObjectName(segment) {
            return "", exception.NewError("storage key names a temp object of the reserved .melody-storage- namespace", map[string]any{"key": diagnosticStorageKey(key)}, nil)
        }

        /* a key spelled like a metadata object would be read as the content type of another key, and replaced or removed by its writes */
        if true == isStorageMetadataObjectName(segment) {
            return "", exception.NewError("storage key names a metadata object of the reserved .melody-storage- namespace", map[string]any{"key": diagnosticStorageKey(key)}, nil)
        }

        /* a key spelled like a lock file would be locked and removed by the writers of another key */
        if true == isStorageLockObjectName(segment) {
            return "", exception.NewError("storage key names a lock file of the reserved .melody-storage- namespace", map[string]any{"key": diagnosticStorageKey(key)}, nil)
        }
    }

    return cleaned, nil
}

/* storageKeyCarriesParentSegment reports whether a key, its backslashes already read as separators, holds a ".." segment */
func storageKeyCarriesParentSegment(normalizedKey string) bool {
    for _, segment := range strings.Split(normalizedKey, "/") {
        if ".." == segment {
            return true
        }
    }

    return false
}

/* isStorageTemporaryObjectName matches exactly the names createStorageTemporaryFile gives: the reserved prefix, a sha256 in lowercase hex, a dot, the random part and the suffix. */
func isStorageTemporaryObjectName(name string) bool {
    const reservedPrefix = ".melody-storage-"

    if false == strings.HasPrefix(name, reservedPrefix) || false == strings.HasSuffix(name, storageTemporaryObjectSuffix) {
        return false
    }

    body := strings.TrimSuffix(strings.TrimPrefix(name, reservedPrefix), storageTemporaryObjectSuffix)
    if 64+1+16 != len(body) || '.' != body[64] {
        return false
    }

    for _, character := range body[:64] {
        if ('0' > character || '9' < character) && ('a' > character || 'f' < character) {
            return false
        }
    }

    return isStorageTemporaryRandomPart(body[65:])
}

/* isStorageMetadataObjectName matches exactly the names storageMetadataKey gives: the reserved prefix, a sha256 in lowercase hex, a dot and the metadata suffix. */
func isStorageMetadataObjectName(name string) bool {
    return isStorageReservedDigestName(name, storageMetadataObjectSuffix)
}

func isStorageLockObjectName(name string) bool {
    return isStorageReservedDigestName(name, storageLockObjectSuffix)
}

func isStorageReservedDigestName(name string, suffix string) bool {
    const reservedPrefix = ".melody-storage-"

    if false == strings.HasPrefix(name, reservedPrefix) || false == strings.HasSuffix(name, "."+suffix) {
        return false
    }

    digest := strings.TrimSuffix(strings.TrimPrefix(name, reservedPrefix), "."+suffix)
    if 64 != len(digest) {
        return false
    }

    for _, character := range digest {
        if ('0' > character || '9' < character) && ('a' > character || 'f' < character) {
            return false
        }
    }

    return true
}

var _ storagecontract.Storage = (*LocalStorage)(nil)

/* openStorageBaseDirectory is the construction's open, a seam so its refusal is provable under a user whom no mode refuses */
var openStorageBaseDirectory = os.OpenRoot

const storageDiagnosticKeyLimit = 256

/* diagnosticStorageKey is the key a refusal or a journal record names: cut on a rune boundary, its control characters and invalid bytes escaped, since a key may come from a request */
func diagnosticStorageKey(key string) string {
    bounded := internal.BoundDiagnosticTextWithin(key, storageDiagnosticKeyLimit)
    if -1 == strings.IndexFunc(bounded, unicode.IsControl) && true == utf8.ValidString(bounded) {
        return bounded
    }

    quoted := strconv.Quote(bounded)

    return quoted[1 : len(quoted)-1]
}
