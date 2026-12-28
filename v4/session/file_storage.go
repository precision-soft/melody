package session

import (
    "bytes"
    "context"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "math"
    "os"
    "path/filepath"
    "strings"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* FileStorageConfig tunes the storage NewFileStorage builds over a path or NewFileStorageOverFile over an open handle. */
type FileStorageConfig struct {
    /* JournalDisabled writes the whole snapshot on every Save and Delete over a path; a journal left at the path is replayed and compacted at construction, then removed. */
    JournalDisabled bool

    /* JournalMaxBytes is the journal size past which a write compacts it into the snapshot: 8 MiB when left out, at least 64 KiB, unlimited refused. */
    JournalMaxBytes bound.Count

    /* Logger journals what the construction replayed or discarded and each failed threshold compaction; nil is the emergency logger, a typed nil is refused. */
    Logger loggingcontract.Logger

    /* MaxSessions bounds the sessions held at once: 100,000 when left out, at least 1, unlimited admitted; at the ceiling a new id is refused. */
    MaxSessions bound.Count

    /* MaxValueBytes bounds one session's values as EncodeValues writes them: 1 MiB when left out, at least 1 KiB, unlimited admitted; a Save past it is refused with ErrSessionValueTooLarge. */
    MaxValueBytes bound.Count

    /* Clock is where every expiry instant is read; nil is the system clock, and the file persists the wall reading. */
    Clock clockcontract.Clock

    /* FileMode is the permission of the session file, DefaultFileStorageFileMode when left out; see .documentation/package/SESSION.md. */
    FileMode os.FileMode

    /* SupportedFormatVersions is ApplicationConfig.SupportedFormatVersions: a snapshot without the format marker is read only when FormatVersion3 is listed, then rewritten marked; nil is the current version and FormatVersion3. */
    SupportedFormatVersions []serializercontract.FormatVersion

    /* DirectoryMode is the creation mode of every missing directory of the path; see .documentation/package/SESSION.md. */
    DirectoryMode os.FileMode

    /* LockWaitTimeout is how long the construction waits for the path's lock another storage holds, 5s by default. */
    LockWaitTimeout bound.Duration
}

const (
    /* DefaultFileStorageFileMode is the permission of the session file and its journal when FileStorageConfig.FileMode is left out: the file holds every session's data, so only its owner reads it. */
    DefaultFileStorageFileMode os.FileMode = 0o600
    /* DefaultFileStorageDirectoryMode is the permission a missing session directory is created with when FileStorageConfig.DirectoryMode is left out. */
    DefaultFileStorageDirectoryMode os.FileMode = 0o700
)

/* the session file holds every session's data, a credential each: a mode granting others any bit is refused */
const (
    sessionFileModeOtherBits        os.FileMode = 0o007
    sessionFileModeOtherBitsRefusal             = "the session file and directory modes must grant others nothing: the file holds every session's data"
)

type sessionFileModes struct {
    file      os.FileMode
    directory os.FileMode
}

func resolveSessionFileModes(config FileStorageConfig) (sessionFileModes, error) {
    fileMode, fileModeErr := internal.ResolveCreationMode(config.FileMode, DefaultFileStorageFileMode, internal.JournalFileModeFloor, internal.FileModeRefusal, "FileStorageConfig.FileMode")
    if nil != fileModeErr {
        return sessionFileModes{}, fileModeErr
    }

    directoryMode, directoryModeErr := internal.ResolveCreationMode(config.DirectoryMode, DefaultFileStorageDirectoryMode, internal.JournalDirectoryModeFloor, internal.DirectoryModeRefusal, "FileStorageConfig.DirectoryMode")
    if nil != directoryModeErr {
        return sessionFileModes{}, directoryModeErr
    }

    for _, configured := range []struct {
        mode  os.FileMode
        field string
    }{
        {mode: fileMode, field: "FileStorageConfig.FileMode"},
        {mode: directoryMode, field: "FileStorageConfig.DirectoryMode"},
    } {
        if 0 != configured.mode&sessionFileModeOtherBits {
            return sessionFileModes{}, exception.NewError(
                sessionFileModeOtherBitsRefusal,
                exceptioncontract.Context{
                    "field": configured.field,
                    "value": fmt.Sprintf("%#o", uint32(configured.mode)),
                },
                nil,
            )
        }
    }

    return sessionFileModes{file: fileMode, directory: directoryMode}, nil
}

const defaultFileStorageMaxValueBytes = 1 << 20

var fileStorageMaxValueBytesRule = bound.Rule[int]{
    Name:              "FileStorageConfig.MaxValueBytes",
    Default:           defaultFileStorageMaxValueBytes,
    Minimum:           1024,
    UnlimitedAdmitted: true,
}

var fileStorageLockWaitTimeoutRule = bound.Rule[time.Duration]{
    Name:    "FileStorageConfig.LockWaitTimeout",
    Default: 5 * time.Second,
    Minimum: 0,
}

var fileStorageMaxSessionsRule = bound.Rule[int]{
    Name:              "FileStorageConfig.MaxSessions",
    Default:           DefaultMaxSessions,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

/* NewFileStorage persists to path, a file the storage owns, through a snapshot and a synced journal. */
func NewFileStorage(path string, config FileStorageConfig) (*FileStorage, error) {
    if "" == path {
        return nil, exception.NewError("session file storage path is empty", exceptioncontract.Context{"argument": "path"}, nil)
    }

    return newFileStorage(path, nil, config)
}

/* NewFileStorageOverFile persists through file, an open handle the caller keeps owning, every write rewriting the whole snapshot, never journaled, so a crash mid-write can leave a torn document; a nil file is refused naming the argument. */
func NewFileStorageOverFile(file *os.File, config FileStorageConfig) (*FileStorage, error) {
    if nil == file {
        return nil, exception.NewError("session file storage file is nil", exceptioncontract.Context{"argument": "file"}, nil)
    }

    return newFileStorage("", file, config)
}

func newFileStorage(path string, file *os.File, config FileStorageConfig) (*FileStorage, error) {
    maxSessions, maxSessionsErr := bound.Resolve(config.MaxSessions, fileStorageMaxSessionsRule)
    if nil != maxSessionsErr {
        return nil, maxSessionsErr
    }

    maxValueBytes, maxValueBytesErr := bound.Resolve(config.MaxValueBytes, fileStorageMaxValueBytesRule)
    if nil != maxValueBytesErr {
        return nil, maxValueBytesErr
    }

    journalMaxBytes, journalMaxBytesErr := bound.Resolve(config.JournalMaxBytes, fileStorageJournalMaxBytesRule)
    if nil != journalMaxBytesErr {
        return nil, journalMaxBytesErr
    }

    logger, loggerErr := logging.ResolveOptionalLogger(config.Logger, "session file storage", "FileStorageConfig.Logger")
    if nil != loggerErr {
        return nil, loggerErr
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "session file storage", "FileStorageConfig.Clock")
    if nil != clockErr {
        return nil, clockErr
    }

    modes, modesErr := resolveSessionFileModes(config)
    if nil != modesErr {
        return nil, modesErr
    }

    lockWaitTimeout, lockWaitTimeoutErr := bound.Resolve(config.LockWaitTimeout, fileStorageLockWaitTimeoutRule)
    if nil != lockWaitTimeoutErr {
        return nil, lockWaitTimeoutErr
    }

    supportedFormatVersions, supportedFormatVersionsErr := legacyv3.ResolveSupportedFormatVersions(config.SupportedFormatVersions)
    if nil != supportedFormatVersionsErr {
        return nil, exception.NewError("the supported format versions are refused", exceptioncontract.Context{"field": "FileStorageConfig.SupportedFormatVersions"}, supportedFormatVersionsErr)
    }

    format := sessionSnapshotFormat{supported: supportedFormatVersions, logger: logger}

    var storage *FileStorage
    var storageErr error

    if nil != file {
        storage, storageErr = newFileStorageFromFile(file, clockInstance, format)
    } else {
        storage, storageErr = newFileStorageFromPath(path, clockInstance, false == config.JournalDisabled, journalMaxBytes, logger, modes, format, lockWaitTimeout.Value)
    }

    if nil != storageErr {
        return nil, storageErr
    }

    storage.maxSessions = maxSessions
    storage.maxValueBytes = maxValueBytes
    storage.logger = logger
    storage.earliestExpiry = storage.earliestExpiryLocked()

    for _, entry := range storage.sessionById {
        if entry.AdmittedAt > storage.lastAdmittedAt {
            storage.lastAdmittedAt = entry.AdmittedAt
        }
    }

    return storage, nil
}

func newFileStorageFromPath(path string, clockInstance clockcontract.Clock, journalEnabled bool, journalMaxBytes bound.Resolved[int], logger loggingcontract.Logger, modes sessionFileModes, format sessionSnapshotFormat, lockWaitTimeout time.Duration) (*FileStorage, error) {
    trimmedPath := filepath.Clean(path)
    if "." == trimmedPath {
        return nil, exception.NewError(
            "invalid session storage path",
            exceptioncontract.Context{
                "path": path,
            },
            nil,
        )
    }

    directoryPath := filepath.Dir(trimmedPath)
    err := os.MkdirAll(directoryPath, modes.directory)
    if nil != err {
        return nil, exception.NewError(
            "failed to create session storage directory",
            exceptioncontract.Context{
                "path": directoryPath,
            },
            err,
        )
    }

    /* the lock file is derived from the path, so a path reached through a symlink is read as the file it names: two spellings of one file take one lock */
    trimmedPath = canonicalSessionFileStoragePath(trimmedPath)

    lockFile, lockErr := lockSessionFileStorage(trimmedPath, modes.file, logger, lockWaitTimeout)
    if nil != lockErr {
        return nil, lockErr
    }

    removeOrphanSessionTemporaryFiles(trimmedPath)

    decoded, thirdMajor, err := readSessionFileAtPath(trimmedPath, format)
    if nil != err {
        releaseSessionFileStorageLock(lockFile)

        return nil, err
    }

    storage := &FileStorage{
        path:            trimmedPath,
        ownsFile:        true,
        sessionById:     decoded,
        reservation:     newPlaceReservation(),
        clock:           clockInstance,
        journalMaxBytes: journalMaxBytes,
        modes:           modes,
        lockFile:        lockFile,
    }

    /* a snapshot of the third major is rewritten at once, so it is read through the translation once */
    journalErr := storage.openJournal(journalEnabled, logger, thirdMajor)
    if nil != journalErr {
        releaseSessionFileStorageLock(lockFile)

        return nil, journalErr
    }

    storage.indexAccountsLocked()

    return storage, nil
}

/* replayed even with the journal off, so turning it off loses no write */
func (instance *FileStorage) openJournal(journalEnabled bool, logger loggingcontract.Logger, rewriteSnapshot bool) error {
    journalPath := sessionJournalPath(instance.path)

    if false == journalEnabled {
        if _, statErr := os.Stat(journalPath); true == os.IsNotExist(statErr) {
            if true == rewriteSnapshot {
                return instance.flushLocked()
            }

            return nil
        }
    }

    snapshotDigest, digestErr := sessionSnapshotDigest(instance.path)
    if nil != digestErr {
        return digestErr
    }

    journal, replay, openErr := openSessionJournal(instance.path, snapshotDigest, instance.sessionById, instance.modes.file)
    if nil != openErr {
        return openErr
    }

    instance.journal = journal

    reportSessionJournalReplay(logger, instance.path, replay)

    var settleErr error
    if 0 < replay.replayed || true == rewriteSnapshot {
        settleErr = instance.compactLocked()
    } else {
        settleErr = instance.resetJournalLocked(snapshotDigest)
    }

    if nil != settleErr {
        _ = journal.Close()

        return exception.NewError("failed to settle the session storage journal at construction", exceptioncontract.Context{"path": journalPath}, settleErr)
    }

    if true == journalEnabled {
        return nil
    }

    instance.journal = nil

    if closeErr := journal.Close(); nil != closeErr {
        return exception.NewError("failed to close the session storage journal", exceptioncontract.Context{"path": journalPath}, closeErr)
    }

    if removeErr := os.Remove(journalPath); nil != removeErr {
        return exception.NewError("failed to remove the compacted session storage journal", exceptioncontract.Context{"path": journalPath}, removeErr)
    }

    return nil
}

func newFileStorageFromFile(fileInstance *os.File, clockInstance clockcontract.Clock, format sessionSnapshotFormat) (*FileStorage, error) {
    if handleErr := refuseUnwritableHandle(fileInstance); nil != handleErr {
        return nil, handleErr
    }

    decoded, thirdMajor, err := readSessionFileFromHandle(fileInstance, format)
    if nil != err {
        return nil, err
    }

    if true == thirdMajor {
        if rewriteErr := writeSessionFileInPlace(fileInstance, decoded); nil != rewriteErr {
            return nil, rewriteErr
        }
    }

    storage := &FileStorage{
        file:        fileInstance,
        ownsFile:    false,
        sessionById: decoded,
        reservation: newPlaceReservation(),
        clock:       clockInstance,
    }

    storage.indexAccountsLocked()

    return storage, nil
}

/* FileStorage is recommended for development only: values round-trip through JSON, so after a restart an int reads back float64. Every door honours its context on entry alone, and a write that began runs to its end. */
type FileStorage struct {
    maxSessions    bound.Resolved[int]
    maxValueBytes  bound.Resolved[int]
    earliestExpiry int64
    mutex          sync.Mutex
    path           string
    file           *os.File
    ownsFile       bool
    closed         bool
    clock          clockcontract.Clock
    logger         loggingcontract.Logger

    journal                *os.File
    journalSize            int64
    journalHeaderSize      int64
    journalMaxBytes        bound.Resolved[int]
    journalNeedsCompaction bool
    journalSeam            func(point journalPoint)
    modes                  sessionFileModes
    /* set by the first failed compaction past the threshold, so an unwritable directory is reported once and not by every save */
    journalCompactionFailing bool
    /* held from construction to close, so a second storage on the path, in this process or another, is refused */
    lockFile *os.File

    sessionById    map[string]fileSessionEntry
    idsByAccount   map[string]map[string]struct{}
    reservation    *placeReservation
    lastAdmittedAt int64
}

/* storeEntryLocked and removeEntryLocked are the only writers of sessionById after construction, so idsByAccount names every id held under an account and Admit reads that account's ids alone */
func (instance *FileStorage) storeEntryLocked(sessionId string, entry fileSessionEntry) {
    if previous, exists := instance.sessionById[sessionId]; true == exists && previous.Account != entry.Account {
        instance.unindexAccountLocked(sessionId, previous.Account)
    }

    instance.sessionById[sessionId] = entry

    if "" != entry.Account {
        ids, exists := instance.idsByAccount[entry.Account]
        if false == exists {
            ids = make(map[string]struct{})
            instance.idsByAccount[entry.Account] = ids
        }

        ids[sessionId] = struct{}{}
    }
}

func (instance *FileStorage) removeEntryLocked(sessionId string) {
    if previous, exists := instance.sessionById[sessionId]; true == exists {
        instance.unindexAccountLocked(sessionId, previous.Account)
    }

    delete(instance.sessionById, sessionId)
}

func (instance *FileStorage) unindexAccountLocked(sessionId string, account string) {
    ids, exists := instance.idsByAccount[account]
    if false == exists {
        return
    }

    delete(ids, sessionId)
    if 0 == len(ids) {
        delete(instance.idsByAccount, account)
    }
}

func (instance *FileStorage) indexAccountsLocked() {
    instance.idsByAccount = make(map[string]map[string]struct{})
    for sessionId, entry := range instance.sessionById {
        if "" != entry.Account {
            instance.storeEntryLocked(sessionId, entry)
        }
    }
}

type fileSessionEntry struct {
    Data       storedValues `json:"data"`
    ExpiresAt  int64        `json:"expiresAt"`
    Account    string       `json:"account,omitempty"`
    AdmittedAt int64        `json:"admittedAt,omitempty"`
}

func (instance *FileStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Load"); nil != nilErr {
        return sessioncontract.LoadResult{}, nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return sessioncontract.LoadResult{}, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return sessioncontract.LoadResult{}, exception.NewError("session id is required in load session", nil, ErrSessionIdRequired)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return sessioncontract.LoadResult{}, doneErr
    }

    entry, exists := instance.sessionById[sessionId]
    if false == exists {
        return sessioncontract.LoadResult{}, nil
    }

    if 0 != entry.ExpiresAt && instance.clock.Now().UnixNano() >= entry.ExpiresAt {
        /* the journal needs no record: the replay drops a lapsed session by its expiry */
        if nil != instance.journal {
            instance.removeEntryLocked(sessionId)

            return sessioncontract.LoadResult{}, nil
        }

        /* the flush failure is not returned: this load's answer is settled, and an error would answer 503 where a fresh session is served */
        _ = instance.flushLocked()

        return sessioncontract.LoadResult{}, nil
    }

    return sessioncontract.LoadResult{Values: internal.CopyAnyMap(entry.Data), Found: true}, nil
}

func (instance *FileStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Save"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return exception.NewError("session id is required in save session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    /* asked before the pending compaction, so a caller whose context ended pays for none */
    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    if valueErr := instance.refuseValuePastBound(data); nil != valueErr {
        return valueErr
    }

    expiresAt := int64(0)
    if 0 < expiry {
        expiresAt = saturatedExpiry(instance.clock.Now(), expiry)
    }

    if nil != instance.journal {
        if pendingErr := instance.compactPendingLocked(); nil != pendingErr {
            return pendingErr
        }
    }

    previousEntry, hadPrevious := instance.sessionById[sessionId]
    previousLastAdmittedAt := instance.lastAdmittedAt
    now := instance.clock.Now().UnixNano()

    entry := fileSessionEntry{
        Data:      internal.CopyAnyMap(data),
        ExpiresAt: expiresAt,
    }

    /* a lapsed entry saved again comes back as a new one, the newest of the account its values carry */
    if 0 == previousEntry.ExpiresAt || now < previousEntry.ExpiresAt {
        entry.Account = previousEntry.Account
        entry.AdmittedAt = previousEntry.AdmittedAt
    }

    if "" == entry.Account {
        if account := SavedAccount(data); "" != account {
            entry.Account = account
            entry.AdmittedAt = instance.nextAdmittedAtLocked(now)
        }
    }

    if false == hadPrevious {
        if refusedErr := instance.refuseNewSessionAtCeilingLocked(sessionId); nil != refusedErr {
            return refusedErr
        }
    }

    instance.storeEntryLocked(sessionId, entry)

    if 0 != expiresAt && expiresAt < instance.earliestExpiry {
        instance.earliestExpiry = expiresAt
    }

    if nil != instance.journal {
        appendErr := instance.appendJournalRecordLocked(saveJournalRecord(sessionId, entry))
        if nil != appendErr {
            instance.lastAdmittedAt = previousLastAdmittedAt

            if true == hadPrevious {
                instance.storeEntryLocked(sessionId, previousEntry)
            } else {
                instance.removeEntryLocked(sessionId)
            }

            return appendErr
        }

        instance.reservation.release(sessionId)
        instance.purgeLapsedInMemoryLocked()
        instance.compactPastThresholdLocked()

        return nil
    }

    flushErr := instance.flushLocked()
    if nil != flushErr {
        /* rolled back on a flush failure, unless it struck after the new document was written */
        if true == exception.ChainIs(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
            instance.reservation.release(sessionId)
        } else {
            instance.lastAdmittedAt = previousLastAdmittedAt

            if true == hadPrevious {
                instance.storeEntryLocked(sessionId, previousEntry)
            } else {
                instance.removeEntryLocked(sessionId)
            }
        }

        return flushErr
    }

    instance.reservation.release(sessionId)

    return nil
}

/* fileStorageDeepValueBytes is the least a value nested near the depth encoding/json refuses takes, two bytes a level */
const fileStorageDeepValueBytes = 2 * 9_000

/* encoded under every bound, unlimited too, so a value that does not encode fails alike; the snapshot nests the entry deeper than its own document, so a value long enough to near the depth limit is encoded inside one */
func (instance *FileStorage) refuseValuePastBound(data map[string]any) error {
    encoded, encodeErr := EncodeValues(data)
    if nil != encodeErr {
        return encodeErr
    }

    if fileStorageDeepValueBytes <= len(encoded) {
        if _, snapshotErr := encodeSessionSnapshot(map[string]fileSessionEntry{"": {Data: data}}); nil != snapshotErr {
            return snapshotErr
        }
    }

    if true == instance.maxValueBytes.Unlimited || len(encoded) <= instance.maxValueBytes.Value {
        return nil
    }

    return exception.NewError(
        "the session value is past its size bound",
        exceptioncontract.Context{
            "field":    fileStorageMaxValueBytesRule.Name,
            "bytes":    len(encoded),
            "maxBytes": instance.maxValueBytes.Value,
        },
        ErrSessionValueTooLarge,
    )
}

/* sweeps only once an entry can have lapsed, so a flood of refused saves does not walk the whole table each time */
func (instance *FileStorage) refuseNewSessionAtCeilingLocked(sessionId string) error {
    if true == instance.maxSessions.Unlimited || len(instance.sessionById)+len(instance.reservation.expiryById) < instance.maxSessions.Value {
        return nil
    }

    nowTime := instance.clock.Now()
    if true == instance.reservation.holds(sessionId, nowTime) {
        return nil
    }

    now := nowTime.UnixNano()
    if now >= instance.earliestExpiry {
        instance.purgeExpiredLocked()
        instance.earliestExpiry = instance.earliestExpiryLocked()
    }

    if len(instance.sessionById)+instance.reservation.count(nowTime) < instance.maxSessions.Value {
        return nil
    }

    return exception.NewError(
        "the session file storage is full",
        exceptioncontract.Context{
            "field":       fileStorageMaxSessionsRule.Name,
            "maxSessions": instance.maxSessions.Value,
        },
        exception.MarkInfrastructureFailure(ErrStorageFull),
    )
}

func (instance *FileStorage) earliestExpiryLocked() int64 {
    earliestExpiry := int64(math.MaxInt64)

    for _, entry := range instance.sessionById {
        if 0 != entry.ExpiresAt && entry.ExpiresAt < earliestExpiry {
            earliestExpiry = entry.ExpiresAt
        }
    }

    return earliestExpiry
}

func (instance *FileStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Delete"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return exception.NewError("session id is required in delete session", nil, ErrSessionIdRequired)
    }

    /* asked before the unknown-id shortcut, so a done context is answered one way */
    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    /* a reservation lives in memory only, so handing it on writes nothing */
    if _, exists := instance.sessionById[sessionId]; false == exists {
        if false == instance.maxSessions.Unlimited {
            instance.reservation.handOn(sessionId, options.ReplacedBy, instance.clock.Now())
        }

        return nil
    }

    if nil != instance.journal {
        if pendingErr := instance.compactPendingLocked(); nil != pendingErr {
            return pendingErr
        }
    }

    previousEntry := instance.sessionById[sessionId]
    instance.removeEntryLocked(sessionId)

    if false == instance.maxSessions.Unlimited {
        now := instance.clock.Now()
        if 0 == previousEntry.ExpiresAt {
            instance.reservation.reserve(options, time.Time{}, now)
        } else if now.UnixNano() < previousEntry.ExpiresAt {
            instance.reservation.reserve(options, time.Unix(0, previousEntry.ExpiresAt), now)
        }
    }

    if nil != instance.journal {
        appendErr := instance.appendJournalRecordLocked(sessionJournalRecord{
            Operation: sessionJournalOperationDelete,
            Id:        sessionId,
        })
        if nil != appendErr {
            instance.storeEntryLocked(sessionId, previousEntry)
            instance.reservation.release(options.ReplacedBy)

            return appendErr
        }

        instance.purgeLapsedInMemoryLocked()
        instance.compactPastThresholdLocked()

        return nil
    }

    flushErr := instance.flushLocked()
    if nil != flushErr {
        /* restored on a flush failure, unless it struck after the new document was written */
        if false == exception.ChainIs(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
            instance.storeEntryLocked(sessionId, previousEntry)
            instance.reservation.release(options.ReplacedBy)
        }

        return flushErr
    }

    return nil
}

/* Touch appends one save record over a path with the journal on, or one touch record when it rewrites no value, otherwise it writes the snapshot. */
func (instance *FileStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Touch"); nil != nilErr {
        return false, nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return false, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in touch session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    interval, intervalErr := sessioncontract.ResolveTouchInterval(options.Interval)
    if nil != intervalErr {
        return false, intervalErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return false, doneErr
    }

    now := instance.clock.Now()

    entry, exists := instance.sessionById[sessionId]
    if false == exists || 0 == entry.ExpiresAt || 0 == expiry || now.UnixNano() >= entry.ExpiresAt {
        return false, nil
    }

    if entry.ExpiresAt-now.UnixNano() >= int64(expiry-interval) {
        return false, nil
    }

    touchedData, rewritten := TouchedValues(entry.Data, ttl, options)

    return instance.moveExpiryLocked(sessionId, entry, saturatedExpiry(now, expiry), touchedData, rewritten)
}

/* Shorten appends one touch record over a path with the journal on, or one save record when it rewrites the stored ttl, otherwise it writes the snapshot. */
func (instance *FileStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Shorten"); nil != nilErr {
        return false, nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return false, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in shorten session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return false, doneErr
    }

    now := instance.clock.Now()

    entry, exists := instance.sessionById[sessionId]
    if false == exists || (0 != entry.ExpiresAt && now.UnixNano() >= entry.ExpiresAt) {
        return false, nil
    }

    shortenedData, recorded := ShortenedValues(entry.Data, options)

    expiresAt := saturatedExpiry(now, expiry)
    if 0 == expiry || (0 != entry.ExpiresAt && expiresAt >= entry.ExpiresAt) {
        if false == recorded {
            return false, nil
        }

        expiresAt = entry.ExpiresAt
    }

    return instance.moveExpiryLocked(sessionId, entry, expiresAt, shortenedData, recorded)
}

/* moveExpiryLocked writes the entry's new expiry, and its values when rewritten says they changed */
func (instance *FileStorage) moveExpiryLocked(sessionId string, entry fileSessionEntry, expiresAt int64, data storedValues, rewritten bool) (bool, error) {
    if nil != instance.journal {
        if pendingErr := instance.compactPendingLocked(); nil != pendingErr {
            return false, pendingErr
        }
    }

    previousEntry := entry
    entry.ExpiresAt = expiresAt
    if true == rewritten {
        entry.Data = data
    }
    instance.storeEntryLocked(sessionId, entry)

    if 0 != expiresAt && expiresAt < instance.earliestExpiry {
        instance.earliestExpiry = expiresAt
    }

    if nil != instance.journal {
        record := sessionJournalRecord{
            Operation: sessionJournalOperationTouch,
            Id:        sessionId,
            ExpiresAt: entry.ExpiresAt,
        }
        if true == rewritten {
            record = saveJournalRecord(sessionId, entry)
        }

        appendErr := instance.appendJournalRecordLocked(record)
        if nil != appendErr {
            instance.storeEntryLocked(sessionId, previousEntry)

            return false, appendErr
        }

        instance.purgeLapsedInMemoryLocked()
        instance.compactPastThresholdLocked()

        return true, nil
    }

    if flushErr := instance.flushLocked(); nil != flushErr {
        if false == exception.ChainIs(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
            instance.storeEntryLocked(sessionId, previousEntry)

            return false, flushErr
        }

        return true, flushErr
    }

    return true, nil
}

/* Admit puts back and does not answer a removal whose journal record failed. */
func (instance *FileStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.FileStorage.Admit"); nil != nilErr {
        return sessioncontract.AdmitResult{}, nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return sessioncontract.AdmitResult{}, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    keep, admissionErr := refuseAdmission(sessionId, account, options.Limit)
    if nil != admissionErr {
        return sessioncontract.AdmitResult{}, admissionErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return sessioncontract.AdmitResult{}, doneErr
    }

    now := instance.clock.Now().UnixNano()

    entry, exists := instance.sessionById[sessionId]
    if false == exists || (0 != entry.ExpiresAt && now >= entry.ExpiresAt) {
        return sessioncontract.AdmitResult{}, errSessionNotStoredForAdmission(sessionId)
    }

    if nil != instance.journal {
        if pendingErr := instance.compactPendingLocked(); nil != pendingErr {
            return sessioncontract.AdmitResult{}, pendingErr
        }
    }

    previousEntry := entry
    previousLastAdmittedAt := instance.lastAdmittedAt
    admittedData, settled := AdmittedValues(entry.Data)
    recorded := account != entry.Account || true == settled

    if true == recorded {
        entry.Data = admittedData
        if account != entry.Account {
            entry.Account = account
            entry.AdmittedAt = instance.nextAdmittedAtLocked(now)
        }
        instance.storeEntryLocked(sessionId, entry)
    }

    live := make([]heldAdmission, 0, len(instance.idsByAccount[account]))
    for heldId := range instance.idsByAccount[account] {
        held := instance.sessionById[heldId]
        if 0 != held.ExpiresAt && now >= held.ExpiresAt {
            continue
        }

        live = append(live, heldAdmission{sessionId: heldId, admittedAt: held.AdmittedAt})
    }

    evictedIds := oldestPastLimit(live, sessionId, keep)

    if false == recorded && 0 == len(evictedIds) {
        return sessioncontract.AdmitResult{}, nil
    }

    evictedEntries := make(map[string]fileSessionEntry, len(evictedIds))
    for _, evictedId := range evictedIds {
        evictedEntries[evictedId] = instance.sessionById[evictedId]
        instance.removeEntryLocked(evictedId)
    }

    if nil != instance.journal {
        if true == recorded {
            if appendErr := instance.appendJournalRecordLocked(saveJournalRecord(sessionId, entry)); nil != appendErr {
                instance.storeEntryLocked(sessionId, previousEntry)
                instance.lastAdmittedAt = previousLastAdmittedAt

                for evictedId, evictedEntry := range evictedEntries {
                    instance.storeEntryLocked(evictedId, evictedEntry)
                }

                return sessioncontract.AdmitResult{}, appendErr
            }
        }

        for index, evictedId := range evictedIds {
            appendErr := instance.appendJournalRecordLocked(sessionJournalRecord{
                Operation: sessionJournalOperationDelete,
                Id:        evictedId,
            })
            if nil != appendErr {
                for _, keptId := range evictedIds[index:] {
                    instance.storeEntryLocked(keptId, evictedEntries[keptId])
                }

                return evictedResult(evictedIds[:index]), appendErr
            }
        }

        instance.purgeLapsedInMemoryLocked()
        instance.compactPastThresholdLocked()

        return evictedResult(evictedIds), nil
    }

    if flushErr := instance.flushLocked(); nil != flushErr {
        if true == exception.ChainIs(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
            return evictedResult(evictedIds), flushErr
        }

        instance.storeEntryLocked(sessionId, previousEntry)
        instance.lastAdmittedAt = previousLastAdmittedAt

        for evictedId, evictedEntry := range evictedEntries {
            instance.storeEntryLocked(evictedId, evictedEntry)
        }

        return sessioncontract.AdmitResult{}, flushErr
    }

    return evictedResult(evictedIds), nil
}

/* nextAdmittedAtLocked answers a later instant than any earlier admission, so the order survives a clock that does not move */
func (instance *FileStorage) nextAdmittedAtLocked(now int64) int64 {
    admittedAt := now
    if admittedAt <= instance.lastAdmittedAt {
        admittedAt = instance.lastAdmittedAt + 1
    }

    instance.lastAdmittedAt = admittedAt

    return admittedAt
}

func saveJournalRecord(sessionId string, entry fileSessionEntry) sessionJournalRecord {
    return sessionJournalRecord{
        Operation:  sessionJournalOperationSave,
        Id:         sessionId,
        ExpiresAt:  entry.ExpiresAt,
        Data:       entry.Data,
        Account:    entry.Account,
        AdmittedAt: entry.AdmittedAt,
    }
}

/* UnixNano wraps past 2262, so a very large ttl saturates at the maximum instant */
func saturatedExpiry(now time.Time, expiry time.Duration) int64 {
    expiration := now.Add(expiry)
    if true == expiration.After(time.Unix(0, math.MaxInt64)) {
        return math.MaxInt64
    }

    return expiration.UnixNano()
}

/* CloseWithContext compacts the journal into the snapshot; a failed compaction keeps the journal for the next construction to replay. */
func (instance *FileStorage) CloseWithContext(closeContext context.Context) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return nil
    }

    instance.closed = true
    defer func() {
        releaseSessionFileStorageLock(instance.lockFile)
        instance.lockFile = nil
    }()

    if nil != instance.journal {
        journal := instance.journal

        /* a close past its deadline skips the routine compaction, the journal replaying at the next open; a torn journal is still compacted */
        closeContextDone := nil != closeContext && nil != closeContext.Err()

        var compactErr error
        if (instance.journalHeaderSize < instance.journalSize && false == closeContextDone) || true == instance.journalNeedsCompaction {
            compactErr = instance.compactLocked()
        }
        instance.journal = nil

        closeErr := journal.Close()

        if nil != compactErr {
            return compactErr
        }

        if nil != closeErr {
            return exception.NewError("failed to close session storage journal", nil, closeErr)
        }
    }

    if false == instance.ownsFile {
        instance.file = nil
        return nil
    }

    fileInstance := instance.file
    instance.file = nil

    if nil == fileInstance {
        return nil
    }

    err := fileInstance.Close()
    if nil != err {
        return exception.NewError("failed to close session storage file", nil, err)
    }

    return nil
}

/* the one place a lapsed entry is removed: no caller deletes the expired session it found */
func (instance *FileStorage) purgeExpiredLocked() {
    now := instance.clock.Now().UnixNano()

    for sessionId, entry := range instance.sessionById {
        if 0 != entry.ExpiresAt && now >= entry.ExpiresAt {
            instance.removeEntryLocked(sessionId)
        }
    }
}

func (instance *FileStorage) flushLocked() error {
    instance.purgeExpiredLocked()

    snapshot := instance.sessionById

    if true == instance.ownsFile && "" != instance.path {
        return writeSessionFileAtomically(instance.path, snapshot, instance.modes)
    }

    if nil == instance.file {
        return exception.NewError("session storage file is nil", nil, nil)
    }

    return writeSessionFileInPlace(instance.file, snapshot)
}

type sessionSnapshotFormat struct {
    supported []serializercontract.FormatVersion
    logger    loggingcontract.Logger
}

/* fileSessionSnapshot is the snapshot's document beside the format marker: the sessions by id under one key, so no session id can meet the marker */
type fileSessionSnapshot struct {
    Sessions map[string]fileSessionEntry `json:"sessions"`
}

func readSessionFileAtPath(path string, format sessionSnapshotFormat) (map[string]fileSessionEntry, bool, error) {
    fileInstance, err := os.Open(path)
    if nil != err {
        if true == os.IsNotExist(err) {
            return make(map[string]fileSessionEntry), false, nil
        }

        return nil, false, exception.NewError(
            "failed to open session storage file",
            exceptioncontract.Context{
                "path": path,
            },
            err,
        )
    }

    defer fileInstance.Close()

    return readSessionFileFromHandle(fileInstance, format)
}

func readSessionFileFromHandle(fileInstance *os.File, format sessionSnapshotFormat) (map[string]fileSessionEntry, bool, error) {
    _, err := fileInstance.Seek(0, io.SeekStart)
    if nil != err {
        return nil, false, exception.NewError("failed to seek session storage file", nil, err)
    }

    fileInfo, err := fileInstance.Stat()
    if nil != err {
        return nil, false, exception.NewError("failed to stat session storage file", nil, err)
    }

    decoded := make(map[string]fileSessionEntry)

    if 0 == fileInfo.Size() {
        return decoded, false, nil
    }

    /* the first document alone: an in-place rewrite leaves no stale tail, but a single document is what was ever read */
    var document json.RawMessage
    err = json.NewDecoder(fileInstance).Decode(&document)
    if nil != err {
        return nil, false, exception.NewError("failed to decode session storage file", nil, err)
    }

    _, marked, markerErr := exactjson.ReadMarker(document, serializercontract.FormatMarkerKey)
    if nil != markerErr && false == marked {
        return nil, false, exception.NewError("session storage snapshot must be a JSON object", nil, markerErr)
    }

    if _, objectErr := exactjson.TopLevelKeys(document); nil != objectErr {
        return nil, false, exception.NewError("session storage snapshot must be a JSON object", nil, objectErr)
    }

    snapshot := fileSessionSnapshot{}
    if decodeErr := legacyv3.Decode(legacyv3.PayloadKindSessionSnapshot, document, &snapshot, format.supported, format.logger); nil != decodeErr {
        return nil, false, exception.NewError("failed to decode session storage file", nil, decodeErr)
    }

    if nil == snapshot.Sessions {
        return nil, false, exception.NewError("session storage snapshot must hold its sessions as a JSON object", nil, nil)
    }

    return snapshot.Sessions, false == marked, nil
}

func encodeSessionSnapshot(snapshot map[string]fileSessionEntry) ([]byte, error) {
    var buffer bytes.Buffer

    encoded, encodeErr := exactjson.EncodeMarked(fileSessionSnapshot{Sessions: snapshot}, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
    if nil != encodeErr {
        return nil, exception.NewError("failed to encode session storage file", nil, encodeErr)
    }

    buffer.Write(encoded)
    buffer.WriteByte('\n')

    return buffer.Bytes(), nil
}

func writeSessionFileAtomically(path string, snapshot map[string]fileSessionEntry, modes sessionFileModes) error {
    encoded, encodeErr := encodeSessionSnapshot(snapshot)
    if nil != encodeErr {
        return encodeErr
    }

    return writeSessionBytesAtomically(path, encoded, modes)
}

func writeSessionBytesAtomically(path string, encoded []byte, modes sessionFileModes) error {
    if replaceErr := replaceSessionFileAtomically(path, encoded, modes); nil != replaceErr {
        return replaceErr
    }

    return syncSessionDirectory(filepath.Dir(path))
}

/* durable only once the directory is flushed */
func replaceSessionFileAtomically(path string, encoded []byte, modes sessionFileModes) error {
    directoryPath := filepath.Dir(path)
    err := os.MkdirAll(directoryPath, modes.directory)
    if nil != err {
        return exception.NewError(
            "failed to create session storage directory",
            exceptioncontract.Context{
                "path": directoryPath,
            },
            exception.MarkInfrastructureFailure(err),
        )
    }

    temporaryFile, err := os.CreateTemp(directoryPath, sessionTemporaryPrefix(path)+"*.tmp")
    if nil != err {
        return exception.NewError(
            "failed to create session storage temp file",
            exceptioncontract.Context{
                "path": path,
            },
            exception.MarkInfrastructureFailure(err),
        )
    }

    temporaryPath := temporaryFile.Name()

    /* CreateTemp creates at 0600, and the rename carries the temp file's mode onto the session file */
    err = temporaryFile.Chmod(modes.file)
    if nil != err {
        _ = temporaryFile.Close()
        _ = os.Remove(temporaryPath)

        return exception.NewError("failed to set the mode of the session storage temp file", exceptioncontract.Context{"path": path}, exception.MarkInfrastructureFailure(err))
    }

    _, err = temporaryFile.Write(encoded)
    if nil != err {
        _ = temporaryFile.Close()
        _ = os.Remove(temporaryPath)

        return exception.NewError("failed to write session storage temp file", nil, exception.MarkInfrastructureFailure(err))
    }

    err = temporaryFile.Sync()
    if nil != err {
        _ = temporaryFile.Close()
        _ = os.Remove(temporaryPath)

        return exception.NewError("failed to sync session storage file", nil, exception.MarkInfrastructureFailure(err))
    }

    err = temporaryFile.Close()
    if nil != err {
        _ = os.Remove(temporaryPath)

        return exception.NewError("failed to close session storage temp file", nil, exception.MarkInfrastructureFailure(err))
    }

    err = os.Rename(temporaryPath, path)
    if nil != err {
        _ = os.Remove(temporaryPath)

        return exception.NewError("failed to replace session storage file", nil, exception.MarkInfrastructureFailure(err))
    }

    return nil
}

/* every failure here is over a document already at its path, so each carries the persisted-despite-flush mark */
func syncSessionDirectory(path string) error {
    directory, openErr := os.Open(path)
    if nil != openErr {
        return persistedDespiteFlushFailure(
            "failed to open session storage directory for fsync",
            exceptioncontract.Context{
                "path": path,
            },
            openErr,
        )
    }

    syncErr := directory.Sync()
    closeErr := directory.Close()

    if nil != syncErr {
        return persistedDespiteFlushFailure(
            "failed to fsync session storage directory",
            exceptioncontract.Context{
                "path": path,
            },
            syncErr,
        )
    }

    if nil != closeErr {
        return persistedDespiteFlushFailure(
            "failed to close session storage directory after fsync",
            exceptioncontract.Context{
                "path": path,
            },
            closeErr,
        )
    }

    return nil
}

/* a basename past 200 bytes is replaced by its digest, or CreateTemp's random part would pass the 255-byte component limit */
func sessionTemporaryPrefix(path string) string {
    base := filepath.Base(path)
    if 200 < len(base) {
        digest := sha256.Sum256([]byte(base))
        base = ".melody-session-" + hex.EncodeToString(digest[:])
    }

    return base + "."
}

/* runs at construction, where per-process ownership means nothing is mid-rename */
func removeOrphanSessionTemporaryFiles(path string) {
    directoryPath := filepath.Dir(path)

    entries, readErr := os.ReadDir(directoryPath)
    if nil != readErr {
        return
    }

    prefix := sessionTemporaryPrefix(path)

    for _, entry := range entries {
        if true == entry.IsDir() {
            continue
        }

        name := entry.Name()
        if true == isSessionTemporaryName(name, prefix) {
            _ = os.Remove(filepath.Join(directoryPath, name))
        }
    }
}

/* CreateTemp's random part is decimal digits, so a neighbour whose name extends the prefix is told apart from this storage's own temporary file */
func isSessionTemporaryName(name string, prefix string) bool {
    if false == strings.HasPrefix(name, prefix) || false == strings.HasSuffix(name, ".tmp") {
        return false
    }

    randomPart := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".tmp")
    if "" == randomPart {
        return false
    }

    for _, character := range randomPart {
        if '0' > character || '9' < character {
            return false
        }
    }

    return true
}

/* an appending handle is refused by a zero-length WriteAt and a read-only one by its access mode; a truncate probe would refuse a handle whose writes work */
func refuseUnwritableHandle(fileInstance *os.File) error {
    _, err := fileInstance.WriteAt([]byte{}, 0)
    if nil != err {
        return exception.NewError(
            "session storage file is opened for appending",
            exceptioncontract.Context{
                "name": fileInstance.Name(),
            },
            err,
        )
    }

    writable, modeErr := fileHandleWritable(fileInstance)
    if nil == modeErr && false == writable {
        return exception.NewError(
            "session storage file is opened read-only",
            exceptioncontract.Context{
                "name": fileInstance.Name(),
            },
            nil,
        )
    }

    return nil
}

func writeSessionFileInPlace(fileInstance *os.File, snapshot map[string]fileSessionEntry) error {
    /* encoded first, so a failed encode never touches the live file */
    encoded, err := encodeSessionSnapshot(snapshot)
    if nil != err {
        return err
    }
    buffer := bytes.NewBuffer(encoded)

    /* write first, then truncate to its length, so the file is never empty on disk; WriteAt, since write(2) on an appending descriptor ignores a seek */
    writtenCount, err := fileInstance.WriteAt(buffer.Bytes(), 0)
    if nil != err {
        /* a part-way write already tore the document it replaces */
        if 0 < writtenCount {
            return persistedDespiteFlushFailure("failed to write session storage file after it was partly written", nil, err)
        }

        return exception.NewError("failed to write session storage file", nil, exception.MarkInfrastructureFailure(err))
    }

    /* the new document sits whole at offset 0 and a single Decode ignores a stale tail */
    err = fileInstance.Truncate(int64(buffer.Len()))
    if nil != err {
        return persistedDespiteFlushFailure("failed to truncate session storage file", nil, err)
    }

    err = fileInstance.Sync()
    if nil != err {
        return persistedDespiteFlushFailure("failed to sync session storage file", nil, err)
    }

    return nil
}

var errSessionStoragePersistedDespiteFlushFailure = errors.New("session storage document was persisted before the flush step failed")

func persistedDespiteFlushFailure(message string, context exceptioncontract.Context, cause error) error {
    return exception.NewError(
        message,
        context,
        exception.MarkInfrastructureFailure(errors.Join(cause, errSessionStoragePersistedDespiteFlushFailure)),
    )
}

var _ sessioncontract.Storage = (*FileStorage)(nil)

/* ErrFileStorageLocked is the refusal of a file session storage whose path another storage still holds open. */
var ErrFileStorageLocked = errors.New("the session file storage path is held by another storage")

func sessionFileStorageLockPath(path string) string {
    return strings.TrimSuffix(sessionJournalPath(path), sessionJournalSuffix) + sessionLockSuffix
}

const sessionLockSuffix = ".lock"

/* the first retry of a busy lock and the ceiling its doubling stops at */
const (
    sessionFileStorageLockFirstRetry = 10 * time.Millisecond

    sessionFileStorageLockMaxRetry = 250 * time.Millisecond
)

func lockSessionFileStorage(path string, fileMode os.FileMode, logger loggingcontract.Logger, lockWaitTimeout time.Duration) (*os.File, error) {
    lockPath := sessionFileStorageLockPath(path)

    deadline := time.Now().Add(lockWaitTimeout)
    retry := sessionFileStorageLockFirstRetry

    lockFile, lockErr := internal.TryExclusiveFileLock(lockPath, fileMode)
    for true == errors.Is(lockErr, internal.ErrExclusiveFileLockBusy) {
        remaining := time.Until(deadline)
        if 0 >= remaining {
            return nil, exception.NewError(
                ErrFileStorageLocked.Error(),
                exceptioncontract.Context{"path": path, "lockPath": lockPath, "field": "FileStorageConfig.LockWaitTimeout", "waited": lockWaitTimeout.String()},
                ErrFileStorageLocked,
            )
        }

        time.Sleep(min(retry, remaining))
        retry = min(2*retry, sessionFileStorageLockMaxRetry)

        lockFile, lockErr = internal.TryExclusiveFileLock(lockPath, fileMode)
    }

    if nil != lockErr {
        return nil, exception.NewError("failed to take the session file storage lock", exceptioncontract.Context{"path": path, "lockPath": lockPath}, lockErr)
    }

    if false == internal.ExclusiveFileLockSupported {
        logger.Warning("the session file storage cannot lock its path on this platform: a second process opening the same path is not refused, and the two lose each other's writes", loggingcontract.Context{"path": path})
    }

    return lockFile, nil
}

/* a dangling symlink is followed too, since the snapshot may not be written yet */
func canonicalSessionFileStoragePath(path string) string {
    for range sessionFileStorageSymlinkHops {
        linkInfo, linkErr := os.Lstat(path)
        if nil != linkErr || 0 == linkInfo.Mode()&os.ModeSymlink {
            break
        }

        target, readErr := os.Readlink(path)
        if nil != readErr {
            break
        }

        if false == filepath.IsAbs(target) {
            target = filepath.Join(filepath.Dir(path), target)
        }

        path = filepath.Clean(target)
    }

    resolvedDirectory, directoryErr := filepath.EvalSymlinks(filepath.Dir(path))
    if nil != directoryErr {
        return path
    }

    return filepath.Join(resolvedDirectory, filepath.Base(path))
}

/* the hops linux follows before ELOOP */
const sessionFileStorageSymlinkHops = 40

func releaseSessionFileStorageLock(lockFile *os.File) {
    if nil == lockFile {
        return
    }

    _ = lockFile.Close()
}
