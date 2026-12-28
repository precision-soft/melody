package logging

import (
    "compress/gzip"
    "errors"
    "fmt"
    "io"
    "io/fs"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const (
    /* DefaultRotationMaxBytes is the size a journal generation rotates at when RotationConfig.MaxBytes is left out: 100 MiB. */
    DefaultRotationMaxBytes = 100 * 1024 * 1024
    /* MinimumRotationMaxBytes is the smallest RotationConfig.MaxBytes admitted: 1 MiB. */
    MinimumRotationMaxBytes = 1024 * 1024
    /* DefaultRotationMaxGenerations is how many rotated generations are kept when RotationConfig.MaxGenerations is left out. */
    DefaultRotationMaxGenerations = 5
    /* MinimumRotationMaxAge is the smallest RotationConfig.MaxAge admitted. */
    MinimumRotationMaxAge = time.Minute
    /* RotationLockSuffix is appended to the journal path to name the file every writer of the journal locks while it rotates; it holds when the current generation started. */
    RotationLockSuffix = ".lock"
    /* RotationCompressedSuffix is appended to the name of a generation the rotation gzipped. */
    RotationCompressedSuffix = ".gz"

    rotationFollowInterval  = time.Second
    rotationCompressSettle  = 2 * time.Second
    rotationPartialSuffix   = ".partial"
    rotationDroppingSuffix  = ".dropping"
    rotationHeldReportAfter = time.Minute
)

var (
    errRotationLockBusy    = errors.New("the log rotation lock is held by another writer")
    errRotationUnsupported = errors.New("the log journal rotation is supported on unix only")
)

/* RotationConfig is the rotation policy of a reopenable file writer; see .documentation/package/LOGGING.md. */
type RotationConfig struct {
    /* MaxBytes is the size a generation rotates at: DefaultRotationMaxBytes when left out, at least MinimumRotationMaxBytes; bound.UnlimitedCount() turns the size rotation off, for a journal an external logrotate owns. */
    MaxBytes bound.Count
    /* MaxAge is the age a generation rotates at, counted from its first record: no rotation by age when left out; at least MinimumRotationMaxAge. */
    MaxAge bound.Duration
    /* MaxGenerations is how many rotated generations are kept: DefaultRotationMaxGenerations when left out, at least 1; bound.UnlimitedCount() deletes none. */
    MaxGenerations bound.Count
    /* Compress gzips every rotated generation from <path>.2 up, off the write lock; <path>.1 stays plain, since a writer that has not followed the rotation yet may still append to it. */
    Compress bool
    /* Clock is the clock the age and the follow check read: the system clock when left out; a typed nil is refused. */
    Clock clockcontract.Clock
}

/* RotationMaxBytesRule is the rule, unlimited by default outside unix, RotationConfig.MaxBytes and MELODY_LOG_ROTATE_MAX_BYTES resolve against. */
func RotationMaxBytesRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:              "RotationConfig.MaxBytes",
        Default:           DefaultRotationMaxBytes,
        DefaultUnlimited:  false == RotationSupported,
        Minimum:           MinimumRotationMaxBytes,
        UnlimitedAdmitted: true,
    }
}

/* RotationMaxAgeRule is the rule RotationConfig.MaxAge and MELODY_LOG_ROTATE_MAX_AGE resolve against. */
func RotationMaxAgeRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:             "RotationConfig.MaxAge",
        DefaultUnlimited: true,
        Minimum:          MinimumRotationMaxAge,
    }
}

/* RotationMaxGenerationsRule is the rule RotationConfig.MaxGenerations and MELODY_LOG_ROTATE_MAX_GENERATIONS resolve against. */
func RotationMaxGenerationsRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:              "RotationConfig.MaxGenerations",
        Default:           DefaultRotationMaxGenerations,
        Minimum:           1,
        UnlimitedAdmitted: true,
    }
}

type rotationPolicy struct {
    maxBytes       int64
    maxAge         time.Duration
    maxGenerations int
    compress       bool
    clock          clockcontract.Clock
}

func resolveRotationPolicy(config RotationConfig) (rotationPolicy, error) {
    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "rotation", "RotationConfig.Clock")
    if nil != clockErr {
        return rotationPolicy{}, clockErr
    }

    if false == RotationSupported {
        field := ""
        if false == config.MaxBytes.IsAbsent() && false == config.MaxBytes.IsUnlimited() {
            field = "RotationConfig.MaxBytes"
        } else if false == config.MaxAge.IsAbsent() && false == config.MaxAge.IsUnlimited() {
            field = "RotationConfig.MaxAge"
        }

        if "" != field {
            return rotationPolicy{}, exception.NewError("the log journal rotation is supported on unix only, leave the limit out or set it unlimited", exceptioncontract.Context{"field": field}, errRotationUnsupported)
        }

        return rotationPolicy{clock: clockInstance}, nil
    }

    maxBytes, maxBytesErr := bound.Resolve(config.MaxBytes, RotationMaxBytesRule())
    if nil != maxBytesErr {
        return rotationPolicy{}, maxBytesErr
    }

    maxAge, maxAgeErr := bound.Resolve(config.MaxAge, RotationMaxAgeRule())
    if nil != maxAgeErr {
        return rotationPolicy{}, maxAgeErr
    }

    maxGenerations, maxGenerationsErr := bound.Resolve(config.MaxGenerations, RotationMaxGenerationsRule())
    if nil != maxGenerationsErr {
        return rotationPolicy{}, maxGenerationsErr
    }

    policy := rotationPolicy{
        compress: config.Compress,
        clock:    clockInstance,
    }

    if false == maxBytes.Unlimited {
        policy.maxBytes = int64(maxBytes.Value)
    }

    if false == maxAge.Unlimited {
        policy.maxAge = maxAge.Value
    }

    if false == maxGenerations.Unlimited {
        policy.maxGenerations = maxGenerations.Value
    }

    /* <path>.1 stays plain, so one kept generation leaves compression nothing to gzip: the pair is refused rather than accepted as a no-op */
    if true == policy.compress && true == policy.enabled() && 1 == policy.maxGenerations {
        return rotationPolicy{}, exception.NewError(
            "the log rotation compresses from the second generation up, keep at least 2 generations or turn compression off",
            exceptioncontract.Context{"field": "RotationConfig.Compress", "maxGenerationsField": "RotationConfig.MaxGenerations", "maxGenerations": 1},
            nil,
        )
    }

    return policy, nil
}

func (instance rotationPolicy) enabled() bool {
    return 0 < instance.maxBytes || 0 < instance.maxAge
}

func rotationLockPath(path string) string {
    return path + RotationLockSuffix
}

func generationPath(path string, generation int) string {
    return path + "." + strconv.Itoa(generation)
}

/* applyRotationPolicy runs under the writer's lock, before the write of payloadLength bytes */
func (instance *ReopenableFileWriter) applyRotationPolicy(payloadLength int) {
    now := instance.policy.clock.Now()

    if true == instance.lastFollowCheck.IsZero() || rotationFollowInterval <= now.Sub(instance.lastFollowCheck) {
        instance.lastFollowCheck = now

        followErr := instance.followPath()
        if nil != followErr {
            instance.reportFailure(&instance.followFailing, "the log journal could not follow a rotation of its path", followErr)
        } else {
            instance.followFailing = false
        }
    }

    instance.noteOriginAhead(now)

    if true == now.Before(instance.nextRotationAttempt) {
        return
    }

    if 0 == instance.size {
        if true == instance.ageReached(now) {
            instance.restartIdleGeneration(now)
        }

        return
    }

    if false == instance.rotationDue(payloadLength, now) {
        instance.lockBusySince = time.Time{}

        return
    }

    rotated, rotateErr := instance.rotate(payloadLength, now)

    if true == rotated && true == instance.policy.compress {
        instance.compressions.Add(1)
        go instance.compressGenerations()
    }

    if nil != rotateErr {
        instance.nextRotationAttempt = now.Add(rotationFollowInterval)

        if true == errors.Is(rotateErr, errRotationLockBusy) {
            instance.noteLockBusy(now)
        } else {
            instance.reportFailure(&instance.rotationFailing, "the log journal could not be rotated, the current file keeps the records", rotateErr)
        }

        return
    }

    instance.rotationFailing = false
    instance.lockBusySince = time.Time{}
    instance.lockHeldFailing = false
}

/* noteLockBusy reports, once, a rotation the lock has postponed for over rotationHeldReportAfter: a holder that stopped or an operator's hold left behind */
func (instance *ReopenableFileWriter) noteLockBusy(now time.Time) {
    if true == instance.lockBusySince.IsZero() {
        instance.lockBusySince = now

        return
    }

    if rotationHeldReportAfter <= now.Sub(instance.lockBusySince) {
        instance.reportFailure(&instance.lockHeldFailing, "the log journal rotation is postponed, its lock file has been held for over a minute", errRotationLockBusy)
    }
}

func (instance *ReopenableFileWriter) rotationDue(payloadLength int, now time.Time) bool {
    if 0 == instance.size {
        return false
    }

    if 0 < instance.policy.maxBytes && instance.policy.maxBytes < instance.size+int64(payloadLength) {
        return true
    }

    return instance.ageReached(now)
}

func (instance *ReopenableFileWriter) ageReached(now time.Time) bool {
    startedAt := instance.generationStartedAt
    if true == startedAt.After(now) && false == instance.originAheadSince.IsZero() {
        startedAt = instance.originAheadSince
    }

    return 0 < instance.policy.maxAge && instance.policy.maxAge <= now.Sub(startedAt)
}

/* an origin later than now was written under a clock ahead, or is right while this machine's clock is still behind: the file keeps it, and the age counts in memory from the first record that met it */
func (instance *ReopenableFileWriter) noteOriginAhead(now time.Time) {
    if false == instance.generationStartedAt.After(now) {
        instance.originAheadSince = time.Time{}

        return
    }

    if true == instance.originAheadSince.IsZero() || true == instance.originAheadSince.After(now) {
        instance.originAheadSince = now
    }
}

func (instance *ReopenableFileWriter) reportFailure(failing *bool, message string, cause error) {
    if true == *failing {
        return
    }

    *failing = true
    _, _ = fmt.Fprintf(instance.errorOutput, "melody: %s: %s\n", message, strings.Join(exception.BuildCauseChain(cause, causeChainDefaultDepth), ": "))
}

/* restartIdleGeneration moves the origin of an empty generation past MaxAge to its first record, so an idle journal does not rotate a generation of one record */
func (instance *ReopenableFileWriter) restartIdleGeneration(now time.Time) {
    lockFile, lockErr := acquireRotationLock(rotationLockPath(instance.path), instance.fileMode, false)
    if nil != lockErr {
        instance.nextRotationAttempt = now.Add(rotationFollowInterval)
        if true == errors.Is(lockErr, errRotationLockBusy) {
            instance.noteLockBusy(now)
        }

        return
    }
    defer func() { _ = lockFile.Close() }()

    if followErr := instance.followPath(); nil != followErr || 0 != instance.size || false == instance.ageReached(now) {
        return
    }

    instance.moveGenerationOrigin(lockFile, now)
}

/* moveGenerationOrigin writes the start of the generation into the lock file, a write any writer of the journal may make where setting a file's times needs its owner */
func (instance *ReopenableFileWriter) moveGenerationOrigin(lockFile *os.File, now time.Time) {
    instance.generationStartedAt = now

    originErr := instance.writeOrigin(lockFile, now)
    if nil != originErr {
        instance.reportFailure(&instance.originFailing, "the start of the log journal generation could not be written, its age counts from this process's memory", originErr)

        return
    }

    instance.originFailing = false
}

/* followPath reopens the path when the path names another file than the descriptor, then reads the size and the start of the generation from the files themselves, since another process may have written or rotated them */
func (instance *ReopenableFileWriter) followPath() error {
    descriptorInfo, descriptorStatErr := instance.file.Stat()
    if nil != descriptorStatErr {
        return descriptorStatErr
    }

    pathInfo, pathStatErr := os.Stat(instance.path)
    if nil != pathStatErr || false == os.SameFile(descriptorInfo, pathInfo) {
        freshFile, openErr := openReopenableFile(instance.path, instance.fileMode, instance.directoryMode)
        if nil != openErr {
            return openErr
        }

        _ = instance.file.Close()
        instance.file = freshFile

        descriptorInfo, descriptorStatErr = instance.file.Stat()
        if nil != descriptorStatErr {
            return descriptorStatErr
        }
    }

    instance.size = descriptorInfo.Size()

    origin, originFound := readGenerationOrigin(rotationLockPath(instance.path))
    if true == originFound {
        if true == origin.After(instance.generationStartedAt) || true == origin.Before(instance.followedOrigin) {
            instance.generationStartedAt = origin
            instance.originAheadSince = time.Time{}
        }

        instance.followedOrigin = origin
    }

    return nil
}

/* rotate judges the rotation again under the advisory lock, on the state another process may have changed, and answers whether it rotated; a lock another writer holds answers errRotationLockBusy */
func (instance *ReopenableFileWriter) rotate(payloadLength int, now time.Time) (bool, error) {
    lockFile, lockErr := acquireRotationLock(rotationLockPath(instance.path), instance.fileMode, false)
    if nil != lockErr {
        return false, lockErr
    }
    defer func() { _ = lockFile.Close() }()

    followErr := instance.followPath()
    if nil != followErr {
        return false, followErr
    }

    if false == instance.rotationDue(payloadLength, now) {
        return false, nil
    }

    /* the origin is written before the rename, so no writer ever reads a rotated journal with the previous generation's origin, and put back when the rotation fails */
    previousOrigin, previousFound := readGenerationOrigin(rotationLockPath(instance.path))
    if false == previousFound {
        previousOrigin = instance.generationStartedAt
    }

    originErr := instance.writeOrigin(lockFile, now)
    if nil != originErr {
        return false, exception.NewError("failed to write the start of the generation into the log rotation lock", exceptioncontract.Context{"path": rotationLockPath(instance.path)}, originErr)
    }

    shiftErr := instance.shiftGenerationsAndRenameJournal()
    if nil != shiftErr {
        return false, errors.Join(shiftErr, instance.writeOrigin(lockFile, previousOrigin))
    }

    instance.generationStartedAt = now

    freshFile, openErr := openReopenableFile(instance.path, instance.fileMode, instance.directoryMode)
    if nil != openErr {
        return true, openErr
    }

    _ = instance.file.Close()
    instance.file = freshFile
    instance.size = 0
    instance.lastFollowCheck = now

    return true, nil
}

/* a failed rename puts every generation back, so a retried rotation never drops one */
func (instance *ReopenableFileWriter) shiftGenerationsAndRenameJournal() error {
    highest := instance.policy.maxGenerations
    if 0 == highest {
        highest = 1
        for true == generationExists(instance.path, highest) {
            highest++
        }
    }

    setAside := make([]string, 0, 2)
    restoreSetAside := func() error {
        var restoreErr error
        for _, dropped := range setAside {
            /* a slot a failed unshift left occupied keeps its generation, and the one set aside stays under its .dropping name */
            if _, occupiedErr := os.Lstat(dropped); nil == occupiedErr {
                restoreErr = errors.Join(restoreErr, exception.NewError("a log generation stays set aside, its slot is taken", exceptioncontract.Context{"path": dropped + rotationDroppingSuffix}, nil))

                continue
            }

            restoreErr = errors.Join(restoreErr, instance.rename(dropped+rotationDroppingSuffix, dropped))
        }

        return restoreErr
    }

    if 0 != instance.policy.maxGenerations {
        for _, dropped := range []string{generationPath(instance.path, highest), generationPath(instance.path, highest) + RotationCompressedSuffix} {
            renameErr := instance.rename(dropped, dropped+rotationDroppingSuffix)
            if nil != renameErr && false == errors.Is(renameErr, fs.ErrNotExist) {
                return exception.NewError("failed to drop the oldest log generation", exceptioncontract.Context{"path": dropped}, errors.Join(renameErr, restoreSetAside()))
            }

            if nil == renameErr {
                setAside = append(setAside, dropped)
            }
        }
    }

    unshift := func(from int) error {
        var unshiftErr error
        for generation := from; generation <= highest-1; generation++ {
            for _, suffix := range []string{"", RotationCompressedSuffix} {
                renameErr := instance.rename(generationPath(instance.path, generation+1)+suffix, generationPath(instance.path, generation)+suffix)
                if nil != renameErr && false == errors.Is(renameErr, fs.ErrNotExist) {
                    unshiftErr = errors.Join(unshiftErr, renameErr)
                }
            }
        }

        return errors.Join(unshiftErr, restoreSetAside())
    }

    for generation := highest - 1; 1 <= generation; generation-- {
        for _, suffix := range []string{"", RotationCompressedSuffix} {
            source := generationPath(instance.path, generation) + suffix
            renameErr := instance.rename(source, generationPath(instance.path, generation+1)+suffix)
            if nil != renameErr && false == errors.Is(renameErr, fs.ErrNotExist) {
                return exception.NewError("failed to shift a log generation", exceptioncontract.Context{"path": source}, errors.Join(renameErr, unshift(generation)))
            }
        }
    }

    renameErr := instance.rename(instance.path, generationPath(instance.path, 1))
    if nil != renameErr {
        return exception.NewError(
            "failed to rename the log journal to its first generation",
            exceptioncontract.Context{"path": instance.path},
            errors.Join(renameErr, unshift(1)),
        )
    }

    removeDroppedGenerations(instance.path)

    if 0 != instance.policy.maxGenerations {
        /* generations a larger MaxGenerations kept before go too */
        for generation := highest + 1; true == generationExists(instance.path, generation); generation++ {
            for _, suffix := range []string{"", RotationCompressedSuffix} {
                _ = os.Remove(generationPath(instance.path, generation) + suffix)
            }
        }
    }

    return nil
}

/* removeDroppedGenerations removes every generation set aside under the journal's name, this rotation's and one a crash or a failed restore left */
func removeDroppedGenerations(path string) {
    entries, readErr := os.ReadDir(filepath.Dir(path))
    if nil != readErr {
        return
    }

    prefix := filepath.Base(path) + "."
    for _, entry := range entries {
        name := entry.Name()
        if false == strings.HasPrefix(name, prefix) || false == strings.HasSuffix(name, rotationDroppingSuffix) {
            continue
        }

        /* only <journal>.<n>.dropping and <journal>.<n>.gz.dropping, never another journal sharing the prefix */
        generation := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(name, prefix), rotationDroppingSuffix), RotationCompressedSuffix)
        if _, parseErr := strconv.ParseUint(generation, 10, 32); nil == parseErr {
            _ = os.Remove(filepath.Join(filepath.Dir(path), name))
        }
    }
}

func generationExists(path string, generation int) bool {
    for _, suffix := range []string{"", RotationCompressedSuffix} {
        if _, statErr := os.Stat(generationPath(path, generation) + suffix); nil == statErr {
            return true
        }
    }

    return false
}

/* compressGenerations gzips the plain generations from the second up under the advisory lock, so no rotation shifts one while it is read; it runs off the writer's lock */
func (instance *ReopenableFileWriter) compressGenerations() {
    defer instance.compressions.Done()

    if nil != instance.beforeCompress {
        instance.beforeCompress()
    }

    /* not awaited, so a holder that stopped never parks this goroutine and the Close waiting on it; the generations stay plain until the next rotation compresses them */
    lockFile, lockErr := acquireRotationLock(rotationLockPath(instance.path), instance.fileMode, false)
    if nil != lockErr {
        if false == errors.Is(lockErr, errRotationLockBusy) {
            _, _ = fmt.Fprintf(instance.errorOutput, "melody: the log journal generations could not be compressed: %v\n", lockErr)
        }

        return
    }
    defer func() { _ = lockFile.Close() }()

    for generation := 2; 0 == instance.policy.maxGenerations || generation <= instance.policy.maxGenerations; generation++ {
        plainPath := generationPath(instance.path, generation)

        plainInfo, plainStatErr := os.Stat(plainPath)
        if nil != plainStatErr {
            if false == generationExists(instance.path, generation) {
                return
            }

            continue
        }

        if instance.compressSettle > time.Since(plainInfo.ModTime()) {
            continue
        }

        compressErr := compressGeneration(plainPath, instance.fileMode)
        if nil != compressErr {
            _, _ = fmt.Fprintf(instance.errorOutput, "melody: a log journal generation could not be compressed, it stays plain: %v\n", compressErr)
        }
    }
}

func compressGeneration(plainPath string, fileMode os.FileMode) error {
    compressedPath := plainPath + RotationCompressedSuffix

    if _, compressedStatErr := os.Stat(compressedPath); nil == compressedStatErr {
        return os.Remove(plainPath)
    }

    partialPath := compressedPath + rotationPartialSuffix

    writeErr := writeCompressedGeneration(plainPath, partialPath, fileMode)
    if nil != writeErr {
        _ = os.Remove(partialPath)

        return writeErr
    }

    renameErr := os.Rename(partialPath, compressedPath)
    if nil != renameErr {
        _ = os.Remove(partialPath)

        return renameErr
    }

    return os.Remove(plainPath)
}

func writeCompressedGeneration(plainPath string, partialPath string, fileMode os.FileMode) error {
    plainFile, openErr := os.Open(plainPath)
    if nil != openErr {
        return openErr
    }
    defer func() { _ = plainFile.Close() }()

    partialFile, createErr := os.OpenFile(partialPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode)
    if nil != createErr {
        return createErr
    }

    gzipWriter := gzip.NewWriter(partialFile)

    _, copyErr := io.Copy(gzipWriter, plainFile)
    gzipCloseErr := gzipWriter.Close()
    syncErr := partialFile.Sync()
    closeErr := partialFile.Close()

    return errors.Join(copyErr, gzipCloseErr, syncErr, closeErr)
}

/* ensureRotationLock creates the lock file at the start of the first generation and answers the origin MaxAge counts from: the one the lock file holds, its modification time for a lock file holding none */
func ensureRotationLock(path string, fileMode os.FileMode, now time.Time) (time.Time, error) {
    lockPath := rotationLockPath(path)

    lockFile, createErr := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
    if nil != createErr {
        if false == errors.Is(createErr, fs.ErrExist) {
            return time.Time{}, exception.NewError("failed to create the log rotation lock", exceptioncontract.Context{"path": lockPath}, createErr)
        }

        origin, originFound := readGenerationOrigin(lockPath)
        if false == originFound {
            return now, nil
        }

        return origin, nil
    }
    defer func() { _ = lockFile.Close() }()

    _ = writeGenerationOrigin(lockFile, now)

    return now, nil
}

/* the origin is written twice on one line, so a read racing the write, which takes no lock, is told from a whole one */
func writeGenerationOrigin(lockFile *os.File, origin time.Time) error {
    stamp := fmt.Sprintf("%020d", origin.UnixNano())
    content := []byte(stamp + " " + stamp + "\n")

    _, writeErr := lockFile.WriteAt(content, 0)
    if nil != writeErr {
        return writeErr
    }

    return lockFile.Truncate(int64(len(content)))
}

func readGenerationOrigin(lockPath string) (time.Time, bool) {
    lockFile, openErr := os.Open(lockPath)
    if nil != openErr {
        return time.Time{}, false
    }
    defer func() { _ = lockFile.Close() }()

    buffer := make([]byte, 64)
    read, _ := io.ReadFull(lockFile, buffer)

    if 0 == read {
        lockInfo, statErr := lockFile.Stat()
        if nil != statErr {
            return time.Time{}, false
        }

        return lockInfo.ModTime(), true
    }

    content := string(buffer[:read])
    if 42 != len(content) || ' ' != content[20] || '\n' != content[41] || content[:20] != content[21:41] {
        return time.Time{}, false
    }

    nanoseconds, parseErr := strconv.ParseInt(content[:20], 10, 64)
    if nil != parseErr {
        return time.Time{}, false
    }

    return time.Unix(0, nanoseconds), true
}
