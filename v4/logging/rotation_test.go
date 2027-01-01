package logging

import (
    "context"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "sync"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/exception"
)

var rotationTestEpoch = time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

func TestReopenableFileWriter_RotatesBeforeTheWriteThatWouldPassMaxBytesAndNeverSplitsARecord(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 100, maxGenerations: 5, clock: clock.NewFrozenClock(rotationTestEpoch)})

    record := strings.Repeat("a", 29) + "\n"
    writeRecords(t, writer, record, record, record)

    if _, statErr := os.Stat(generationPath(logPath, 1)); nil == statErr {
        t.Fatalf("expected no rotation while the generation holds 90 of 100 bytes")
    }

    writeRecords(t, writer, record)

    generations := readGenerations(t, logPath)
    if 2 != len(generations) {
        t.Fatalf("expected the journal and one generation, got %d", len(generations))
    }

    if strings.Repeat(record, 3) != generations[1] {
        t.Fatalf("expected the first generation to hold the three whole records written before the threshold, got %q", generations[1])
    }

    if record != generations[0] {
        t.Fatalf("expected the journal to hold the record that would have passed the threshold, got %q", generations[0])
    }
}

func TestReopenableFileWriter_ARecordLargerThanMaxBytesIsWrittenAloneIntoAFreshGeneration(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: clock.NewFrozenClock(rotationTestEpoch)})

    large := strings.Repeat("b", 40) + "\n"
    writeRecords(t, writer, large, "small\n")

    generations := readGenerations(t, logPath)
    if 2 != len(generations) || large != generations[1] || "small\n" != generations[0] {
        t.Fatalf("expected the large record alone in the first generation, got %q", generations)
    }
}

func TestReopenableFileWriter_KeepsMaxGenerationsAndDropsTheOldest(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 2, clock: clock.NewFrozenClock(rotationTestEpoch)})

    writeRecords(t, writer, "record-1\n", "record-2\n", "record-3\n", "record-4\n", "record-5\n")

    generations := readGenerations(t, logPath)
    expected := []string{"record-5\n", "record-4\n", "record-3\n"}

    if fmt.Sprint(expected) != fmt.Sprint(generations) {
        t.Fatalf("expected the journal and the two newest generations %q, got %q", expected, generations)
    }

    if _, statErr := os.Stat(generationPath(logPath, 3)); nil == statErr {
        t.Fatalf("expected the generation past MaxGenerations to be dropped")
    }
}

func TestReopenableFileWriter_UnlimitedMaxGenerationsDeletesNone(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, clock: clock.NewFrozenClock(rotationTestEpoch)})

    for index := 1; 12 >= index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%02d\n", index))
    }

    generations := readGenerations(t, logPath)
    if 12 != len(generations) {
        t.Fatalf("expected the journal and eleven generations, got %d", len(generations))
    }

    if "record-01\n" != generations[11] || "record-12\n" != generations[0] {
        t.Fatalf("expected the oldest record in the highest generation, got %q", generations)
    }
}

func TestReopenableFileWriter_UnlimitedMaxBytesNeverRotates(t *testing.T) {
    directory := t.TempDir()
    logPath := filepath.Join(directory, "application.log")

    writer, newErr := NewReopenableFileWriter(logPath, ReopenableFileWriterConfig{Rotation: RotationConfig{MaxBytes: bound.UnlimitedCount()}})
    if nil != newErr {
        t.Fatalf("unexpected constructor error: %v", newErr)
    }
    defer func() { _ = writer.CloseWithContext(context.Background()) }()

    if true == writer.policy.enabled() {
        t.Fatalf("expected unlimited MaxBytes without MaxAge to turn the rotation off")
    }

    record := []byte(strings.Repeat("c", 64*1024-1) + "\n")
    for index := 0; MinimumRotationMaxBytes/len(record)*3 > index; index++ {
        if _, writeErr := writer.Write(record); nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if 1 != len(entries) {
        t.Fatalf("expected the journal alone, without a generation or a lock, got %d entries", len(entries))
    }
}

func TestNewReopenableFileWriter_TheRotationDefaultsAre100MebibytesAndFiveGenerations(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, newErr := NewReopenableFileWriter(logPath, ReopenableFileWriterConfig{})
    if nil != newErr {
        t.Fatalf("unexpected constructor error: %v", newErr)
    }
    defer func() { _ = writer.CloseWithContext(context.Background()) }()

    if 100*1024*1024 != writer.policy.maxBytes || 5 != writer.policy.maxGenerations || 0 != writer.policy.maxAge || true == writer.policy.compress {
        t.Fatalf("unexpected default policy: %+v", writer.policy)
    }

    if _, statErr := os.Stat(rotationLockPath(logPath)); nil != statErr {
        t.Fatalf("expected the rotation lock beside the journal: %v", statErr)
    }
}

func TestNewReopenableFileWriter_ARotationFieldOutsideItsRuleIsRefusedNamingTheField(t *testing.T) {
    var typedNilClock *clock.FrozenClock

    cases := map[string]RotationConfig{
        "RotationConfig.MaxBytes":       {MaxBytes: bound.Of(1024)},
        "RotationConfig.MaxAge":         {MaxAge: bound.Of(time.Second)},
        "RotationConfig.MaxGenerations": {MaxGenerations: bound.Of(0)},
        "RotationConfig.Clock":          {Clock: typedNilClock},
        "RotationConfig.Compress":       {MaxGenerations: bound.Of(1), Compress: true},
    }

    for field, rotation := range cases {
        _, newErr := NewReopenableFileWriter(filepath.Join(t.TempDir(), "application.log"), ReopenableFileWriterConfig{Rotation: rotation})
        if nil == newErr {
            t.Fatalf("expected %s to be refused", field)
        }

        var exceptionErr *exception.Error
        if false == errors.As(newErr, &exceptionErr) || field != exceptionErr.Context()["field"] {
            t.Fatalf("expected the refusal to name %s, got %v", field, newErr)
        }
    }
}

func TestReopenableFileWriter_RotatesAtMaxAgeOnTheFrozenClock(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})

    writeRecords(t, writer, "first\n")
    frozenClock.Advance(59 * time.Second)
    writeRecords(t, writer, "second\n")

    if _, statErr := os.Stat(generationPath(logPath, 1)); nil == statErr {
        t.Fatalf("expected no rotation before the generation is a minute old")
    }

    frozenClock.Advance(time.Second)
    writeRecords(t, writer, "third\n")

    generations := readGenerations(t, logPath)
    if 2 != len(generations) || "first\nsecond\n" != generations[1] || "third\n" != generations[0] {
        t.Fatalf("expected the minute-old generation rotated before the third record, got %q", generations)
    }

    frozenClock.Advance(59 * time.Second)
    writeRecords(t, writer, "fourth\n")

    if generations = readGenerations(t, logPath); 2 != len(generations) {
        t.Fatalf("expected the age measured from the rotation, got %d generations", len(generations))
    }
}

func TestReopenableFileWriter_AnEmptyGenerationIsNeverRotatedByAge(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})

    frozenClock.Advance(time.Hour)
    writeRecords(t, writer, "first\n")

    if generations := readGenerations(t, logPath); 1 != len(generations) {
        t.Fatalf("expected no empty generation, got %q", generations)
    }
}

func TestReopenableFileWriter_ASecondWriterOnTheSamePathFollowsTheRotationWithoutLosingARecord(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    policy := rotationPolicy{maxBytes: 4096, clock: clock.NewSystemClock()}

    first, _ := newRotationTestWriter(t, logPath, policy)
    second, _ := newRotationTestWriter(t, logPath, policy)

    const recordsPerWriter = 3000

    var waitGroup sync.WaitGroup
    for writerIndex, writer := range []*ReopenableFileWriter{first, second} {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            for index := 0; recordsPerWriter > index; index++ {
                if _, writeErr := writer.Write([]byte(fmt.Sprintf("writer-%d-record-%05d\n", writerIndex, index))); nil != writeErr {
                    t.Errorf("unexpected write error: %v", writeErr)

                    return
                }

                if 0 == index%500 {
                    time.Sleep(rotationFollowInterval / 4)
                }
            }
        }()
    }
    waitGroup.Wait()

    generations := readGenerations(t, logPath)
    counts := countRecords(t, generations)

    if 2*recordsPerWriter != len(counts) {
        t.Fatalf("expected %d distinct records, got %d", 2*recordsPerWriter, len(counts))
    }

    for record, count := range counts {
        if 1 != count {
            t.Fatalf("expected %s once, found %d times", record, count)
        }
    }

    if 3 > len(generations) {
        t.Fatalf("expected the two writers to rotate the journal several times, got %d generations", len(generations)-1)
    }
}

func TestReopenableFileWriter_AFailedRenameKeepsWritingAndReportsOnce(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 20, maxGenerations: 5, clock: frozenClock})

    renameAttempts := 0
    writer.rename = func(source string, destination string) error {
        renameAttempts++

        return errors.New("the volume is read-only")
    }

    for index := 0; 6 > index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
        frozenClock.Advance(rotationFollowInterval)
    }

    generations := readGenerations(t, logPath)
    if 1 != len(generations) || 6 != strings.Count(generations[0], "\n") {
        t.Fatalf("expected every record kept in the journal, got %q", generations)
    }

    if 2 > renameAttempts {
        t.Fatalf("expected the rotation retried, got %d attempts", renameAttempts)
    }

    if 1 != strings.Count(errorOutput.String(), "could not be rotated") {
        t.Fatalf("expected one report for the run of failures, got %q", errorOutput.String())
    }

    writer.rename = os.Rename
    writeRecords(t, writer, "after-repair\n")

    if generations = readGenerations(t, logPath); 2 != len(generations) || "after-repair\n" != generations[0] {
        t.Fatalf("expected the rotation to succeed once the rename does, got %q", generations)
    }
}

func TestReopenableFileWriter_ARetryAfterAFailedRotationWaitsTheFollowInterval(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 20, maxGenerations: 5, clock: clock.NewFrozenClock(rotationTestEpoch)})

    renameAttempts := 0
    writer.rename = func(source string, destination string) error {
        renameAttempts++

        return errors.New("the volume is read-only")
    }

    writeRecords(t, writer, "record-0\n", "record-1\n", "record-2\n", "record-3\n", "record-4\n")

    if 1 != renameAttempts {
        t.Fatalf("expected one attempt within the interval, got %d", renameAttempts)
    }
}

func TestReopenableFileWriter_CompressesTheGenerationOffTheWriteLock(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, compress: true, clock: clock.NewFrozenClock(rotationTestEpoch)})

    held := make(chan struct{})
    compressionReached := make(chan struct{}, 4)
    writer.beforeCompress = func() {
        compressionReached <- struct{}{}
        <-held
    }

    writeRecords(t, writer, "record-1\n", "record-2\n", "record-3\n")

    select {
    case <-compressionReached:
    case <-time.After(5 * time.Second):
        close(held)
        t.Fatalf("expected a rotation to start a compression")
    }

    written := make(chan error, 1)
    go func() {
        _, writeErr := writer.Write([]byte("record-4\n"))
        written <- writeErr
    }()

    select {
    case writeErr := <-written:
        if nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("expected a write to complete while the compression is held")
    }

    close(held)

    if closeErr := writer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if _, statErr := os.Stat(generationPath(logPath, 1)); nil != statErr {
        t.Fatalf("expected the first generation plain: %v", statErr)
    }

    for generation := 2; 3 >= generation; generation++ {
        if _, statErr := os.Stat(generationPath(logPath, generation) + RotationCompressedSuffix); nil != statErr {
            t.Fatalf("expected generation %d compressed: %v", generation, statErr)
        }

        if _, statErr := os.Stat(generationPath(logPath, generation)); nil == statErr {
            t.Fatalf("expected the plain generation %d removed once compressed", generation)
        }
    }

    generations := readGenerations(t, logPath)
    if "record-4\n|record-3\n|record-2\n|record-1\n" != strings.Join(generations, "|") {
        t.Fatalf("unexpected generations %q", generations)
    }

    if "" != errorOutput.String() {
        t.Fatalf("unexpected report %q", errorOutput.String())
    }
}

func TestReopenableFileWriter_ACompressedGenerationShiftsAndIsDroppedPastMaxGenerations(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 3, compress: true, clock: clock.NewFrozenClock(rotationTestEpoch)})

    for index := 1; 4 >= index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
        writer.compressions.Wait()
    }

    writeRecords(t, writer, "record-5\n")
    writer.compressions.Wait()
    writeRecords(t, writer, "record-6\n")
    writer.compressions.Wait()

    generations := readGenerations(t, logPath)
    if "record-6\n|record-5\n|record-4\n|record-3\n" != strings.Join(generations, "|") {
        t.Fatalf("unexpected generations %q", generations)
    }

    if _, statErr := os.Stat(generationPath(logPath, 4) + RotationCompressedSuffix); nil == statErr {
        t.Fatalf("expected the compressed generation past MaxGenerations dropped")
    }
}

func TestReopenableFileWriter_ASighupReopenStillWorksWithRotationOn(t *testing.T) {
    directory := t.TempDir()
    logPath := filepath.Join(directory, "application.log")
    externalPath := filepath.Join(directory, "application.log.external")

    writer, newErr := NewReopenableFileWriter(logPath, ReopenableFileWriterConfig{Rotation: RotationConfig{MaxGenerations: bound.Of(2)}})
    if nil != newErr {
        t.Fatalf("unexpected constructor error: %v", newErr)
    }
    defer func() { _ = writer.CloseWithContext(context.Background()) }()

    if false == writer.policy.enabled() {
        t.Fatalf("expected the rotation on")
    }

    if armErr := writer.ArmReopenOnSignal([]os.Signal{syscall.SIGHUP}); nil != armErr {
        t.Fatalf("unexpected arm error: %v", armErr)
    }

    writeRecords(t, writer, "before\n")

    if renameErr := os.Rename(logPath, externalPath); nil != renameErr {
        t.Fatalf("unexpected rename error: %v", renameErr)
    }

    if killErr := syscall.Kill(os.Getpid(), syscall.SIGHUP); nil != killErr {
        t.Fatalf("unexpected kill error: %v", killErr)
    }

    deadline := time.Now().Add(5 * time.Second)
    for {
        content, readErr := os.ReadFile(logPath)
        if nil == readErr {
            writeRecords(t, writer, "after\n")

            content, readErr = os.ReadFile(logPath)
            if nil != readErr || "after\n" != string(content) {
                t.Fatalf("expected the reopened journal to hold the record written after the signal, got %q (%v)", content, readErr)
            }

            if 0 != writer.size-int64(len("after\n")) {
                t.Fatalf("expected the reopen to count the fresh file, got %d bytes", writer.size)
            }

            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("the journal was not reopened after the signal")
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func TestReopenableFileWriter_TheAgeOriginIsTheLockFileContentNotItsModificationTime(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})

    writeRecords(t, writer, "first\n")
    frozenClock.Advance(time.Minute)
    writeRecords(t, writer, "second\n")

    oldOrigin := rotationTestEpoch.Add(-time.Hour)
    if chtimesErr := os.Chtimes(rotationLockPath(logPath), oldOrigin, oldOrigin); nil != chtimesErr {
        t.Fatalf("unexpected chtimes error: %v", chtimesErr)
    }

    for index := 0; 5 > index; index++ {
        frozenClock.Advance(rotationFollowInterval)
        writeRecords(t, writer, fmt.Sprintf("later-%d\n", index))
    }

    if generations := readGenerations(t, logPath); 2 != len(generations) {
        t.Fatalf("expected one rotation by age, got %d generations: %q", len(generations)-1, generations)
    }

    rotatedAt := rotationTestEpoch.Add(time.Minute)
    if origin, found := readGenerationOrigin(rotationLockPath(logPath)); false == found || false == origin.Equal(rotatedAt) {
        t.Fatalf("expected the lock file to hold the rotation's instant %s, got %s (%t)", rotatedAt, origin, found)
    }
}

func TestReopenableFileWriter_AStaleOriginInTheLockFileNeverMovesTheAgeBack(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})

    writeRecords(t, writer, "first\n")
    frozenClock.Advance(time.Minute)
    writeRecords(t, writer, "second\n")

    lockFile, openErr := os.OpenFile(rotationLockPath(logPath), os.O_RDWR, 0)
    if nil != openErr {
        t.Fatalf("unexpected open error: %v", openErr)
    }
    writeErr := writeGenerationOrigin(lockFile, rotationTestEpoch)
    _ = lockFile.Close()
    if nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    for index := 0; 5 > index; index++ {
        frozenClock.Advance(rotationFollowInterval)
        writeRecords(t, writer, fmt.Sprintf("later-%d\n", index))
    }

    if generations := readGenerations(t, logPath); 2 != len(generations) {
        t.Fatalf("expected the age counted from this writer's rotation, got %d generations: %q", len(generations)-1, generations)
    }
}

func TestReopenableFileWriter_AnIdleGenerationPastMaxAgeStartsAtItsFirstRecord(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})

    frozenClock.Advance(5 * time.Minute)
    writeRecords(t, writer, "first\n")
    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "second\n")

    if generations := readGenerations(t, logPath); 1 != len(generations) {
        t.Fatalf("expected no generation of one record after an idle spell, got %q", generations)
    }

    frozenClock.Advance(time.Minute)
    writeRecords(t, writer, "third\n")

    if generations := readGenerations(t, logPath); 2 != len(generations) || "first\nsecond\n" != generations[1] {
        t.Fatalf("expected the generation rotated a minute after its first record, got %q", generations)
    }
}

func TestReopenableFileWriter_AnOriginWrittenUnderAClockAheadDoesNotHoldTheAgeRotation(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    aheadClock := clock.NewFrozenClock(rotationTestEpoch.AddDate(1, 0, 0))
    aheadWriter, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: aheadClock})
    writeRecords(t, aheadWriter, "first\n")
    aheadClock.Advance(time.Minute)
    writeRecords(t, aheadWriter, "second\n")

    frozenClock := clock.NewFrozenClock(rotationTestEpoch)
    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Minute, maxGenerations: 5, clock: frozenClock})
    writeRecords(t, writer, "third\n")

    if generations := readGenerations(t, logPath); 2 != len(generations) {
        t.Fatalf("expected no rotation at the first record under the right clock, got %q", generations)
    }

    frozenClock.Advance(time.Minute)
    writeRecords(t, writer, "fourth\n")

    if generations := readGenerations(t, logPath); 3 != len(generations) || "second\nthird\n" != generations[1] {
        t.Fatalf("expected the generation rotated a minute later, got %q", generations)
    }
}

func TestReopenableFileWriter_AStartUnderAClockBehindRotatesNothingOnceTheClockIsRight(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    policy := rotationPolicy{maxAge: 24 * time.Hour, maxGenerations: 5}

    firstPolicy := policy
    firstPolicy.clock = clock.NewFrozenClock(rotationTestEpoch)
    firstWriter, _ := newRotationTestWriter(t, logPath, firstPolicy)
    writeRecords(t, firstWriter, "first\n")

    for start := 1; 3 >= start; start++ {
        behindClock := clock.NewFrozenClock(rotationTestEpoch.AddDate(-5, 0, 0))
        behindPolicy := policy
        behindPolicy.clock = behindClock
        writer, _ := newRotationTestWriter(t, logPath, behindPolicy)
        writeRecords(t, writer, "behind\n")
        behindClock.Advance(rotationFollowInterval)
        writeRecords(t, writer, "behind\n")

        behindClock.Advance(rotationTestEpoch.Add(time.Duration(start) * time.Minute).Sub(behindClock.Now()))
        writeRecords(t, writer, "right\n")
    }

    if generations := readGenerations(t, logPath); 1 != len(generations) {
        t.Fatalf("expected no generation rotated by the clock's correction, got %q", generations)
    }
}

func TestReopenableFileWriter_ARefusedJournalRenameKeepsEveryGeneration(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 3, clock: frozenClock})

    for index := 0; 4 > index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
    }

    before := readGenerations(t, logPath)
    if 4 != len(before) {
        t.Fatalf("expected three kept generations, got %q", before)
    }

    writer.rename = func(source string, destination string) error {
        if logPath == source {
            return errors.New("the journal belongs to another user")
        }

        return os.Rename(source, destination)
    }

    for index := 0; 4 > index; index++ {
        frozenClock.Advance(rotationFollowInterval)
        writeRecords(t, writer, fmt.Sprintf("refused-%d\n", index))
    }

    after := readGenerations(t, logPath)
    if 4 != len(after) || before[1] != after[1] || before[2] != after[2] || before[3] != after[3] {
        t.Fatalf("expected every kept generation in place, before %q, after %q", before, after)
    }

    if 1 != strings.Count(errorOutput.String(), "could not be rotated") {
        t.Fatalf("expected one report for the run of failures, got %q", errorOutput.String())
    }

    for _, leftover := range []string{generationPath(logPath, 3) + rotationDroppingSuffix, generationPath(logPath, 4)} {
        if _, statErr := os.Stat(leftover); nil == statErr {
            t.Fatalf("expected no %s after the rollback", leftover)
        }
    }
}

func TestReopenableFileWriter_GenerationsAboveALoweredMaxGenerationsAreRemoved(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    wide, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: clock.NewFrozenClock(rotationTestEpoch)})
    for index := 0; 6 > index; index++ {
        writeRecords(t, wide, fmt.Sprintf("wide-%d\n", index))
    }
    _ = wide.CloseWithContext(context.Background())

    narrow, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 2, clock: clock.NewFrozenClock(rotationTestEpoch)})
    writeRecords(t, narrow, "narrow-0\n")

    generations := readGenerations(t, logPath)
    if 3 != len(generations) {
        t.Fatalf("expected the journal and two generations, got %q", generations)
    }

    for generation := 3; 6 >= generation; generation++ {
        if true == generationExists(logPath, generation) {
            t.Fatalf("expected generation %d removed", generation)
        }
    }
}

func TestReopenableFileWriter_AFreshWriterFollowsTheRotationAtItsFirstWrite(t *testing.T) {
    for _, reopened := range []bool{false, true} {
        t.Run(fmt.Sprintf("reopened=%t", reopened), func(t *testing.T) {
            logPath := filepath.Join(t.TempDir(), "application.log")
            frozenClock := clock.NewFrozenClock(rotationTestEpoch)
            policy := rotationPolicy{maxBytes: 100, maxGenerations: 5, clock: frozenClock}
            record := strings.Repeat("r", 79) + "\n"

            rotating, _ := newRotationTestWriter(t, logPath, policy)
            writeRecords(t, rotating, record)

            follower, _ := newRotationTestWriter(t, logPath, policy)
            if true == reopened {
                writeRecords(t, follower, "f\n")
                if reopenErr := follower.Reopen(); nil != reopenErr {
                    t.Fatalf("unexpected reopen error: %v", reopenErr)
                }
            }

            writeRecords(t, rotating, record)
            writeRecords(t, follower, "late\n")

            generations := readGenerations(t, logPath)
            if false == strings.Contains(generations[0], "late\n") {
                t.Fatalf("expected the record in the fresh journal, got %q", generations)
            }
        })
    }
}

func TestReopenableFileWriter_AHealedFollowFailureDoesNotSilenceARotationFailure(t *testing.T) {
    directory := t.TempDir()
    logDirectory := filepath.Join(directory, "log")
    logPath := filepath.Join(logDirectory, "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 1000, maxGenerations: 5, clock: frozenClock})
    writeRecords(t, writer, "first\n")

    awayDirectory := filepath.Join(directory, "log-away")
    if renameErr := os.Rename(logDirectory, awayDirectory); nil != renameErr {
        t.Fatalf("unexpected rename error: %v", renameErr)
    }
    if writeErr := os.WriteFile(logDirectory, []byte("not a directory"), 0o600); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "while-the-path-is-gone\n")

    if 1 != strings.Count(errorOutput.String(), "could not follow") {
        t.Fatalf("expected the follow failure reported, got %q", errorOutput.String())
    }

    if removeErr := os.Remove(logDirectory); nil != removeErr {
        t.Fatalf("unexpected remove error: %v", removeErr)
    }
    if renameErr := os.Rename(awayDirectory, logDirectory); nil != renameErr {
        t.Fatalf("unexpected rename error: %v", renameErr)
    }

    writer.rename = func(source string, destination string) error {
        return errors.New("the volume is read-only")
    }

    for index := 0; 3 > index; index++ {
        frozenClock.Advance(rotationFollowInterval)
        writeRecords(t, writer, strings.Repeat("x", 400)+"\n")
    }

    if 1 != strings.Count(errorOutput.String(), "could not be rotated") {
        t.Fatalf("expected the rotation failure reported after the follow healed, got %q", errorOutput.String())
    }
}

func TestReopenableFileWriter_AFailedOriginWriteRefusesTheRotation(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: frozenClock})
    writer.writeOrigin = func(lockFile *os.File, origin time.Time) error {
        return errors.New("the lock file refuses the write")
    }

    for index := 0; 3 > index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
        frozenClock.Advance(rotationFollowInterval)
    }

    if generations := readGenerations(t, logPath); 1 != len(generations) || 3 != strings.Count(generations[0], "\n") {
        t.Fatalf("expected no rotation without its origin, got %q", generations)
    }

    if 1 != strings.Count(errorOutput.String(), "failed to write the start of the generation") {
        t.Fatalf("expected the origin failure reported once, got %q", errorOutput.String())
    }
}

func TestReopenableFileWriter_ARefusedJournalRenamePutsTheOriginBack(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: frozenClock})
    writer.rename = func(source string, destination string) error {
        if logPath == source {
            return errors.New("the journal belongs to another user")
        }

        return os.Rename(source, destination)
    }

    writeRecords(t, writer, "record-0\n")
    frozenClock.Advance(time.Hour)
    writeRecords(t, writer, "record-1\n")

    if origin, found := readGenerationOrigin(rotationLockPath(logPath)); false == found || false == origin.Equal(rotationTestEpoch) {
        t.Fatalf("expected the origin of the generation that did not rotate, got %s (%t)", origin, found)
    }
}

func TestReopenableFileWriter_AFailedUnshiftKeepsTheGenerationSetAside(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 3, clock: frozenClock})
    for index := 0; 4 > index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
    }

    shifted := false
    writer.rename = func(source string, destination string) error {
        if logPath == source {
            return errors.New("the journal belongs to another user")
        }

        if generationPath(logPath, 3) == source && generationPath(logPath, 2) == destination && true == shifted {
            return errors.New("the generation is busy")
        }

        if generationPath(logPath, 2) == source && generationPath(logPath, 3) == destination {
            shifted = true
        }

        return os.Rename(source, destination)
    }

    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "refused\n")

    content := ""
    entries, readErr := os.ReadDir(filepath.Dir(logPath))
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }
    for _, entry := range entries {
        data, _ := os.ReadFile(filepath.Join(filepath.Dir(logPath), entry.Name()))
        content += string(data)
    }

    for index := 0; 4 > index; index++ {
        if 1 != strings.Count(content, fmt.Sprintf("record-%d\n", index)) {
            t.Fatalf("expected record-%d kept once, got the files %q", index, content)
        }
    }

    if false == strings.Contains(errorOutput.String(), "stays set aside") {
        t.Fatalf("expected the generation left set aside reported, got %q", errorOutput.String())
    }
}

func TestReopenableFileWriter_ARotationRemovesTheGenerationsSetAside(t *testing.T) {
    directory := t.TempDir()
    logPath := filepath.Join(directory, "application.log")

    leftovers := []string{generationPath(logPath, 7) + rotationDroppingSuffix, generationPath(logPath, 2) + RotationCompressedSuffix + rotationDroppingSuffix}
    foreign := filepath.Join(directory, "application.log.bak.3"+rotationDroppingSuffix)
    for _, path := range append([]string{foreign}, leftovers...) {
        if writeErr := os.WriteFile(path, []byte("left\n"), 0o600); nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }
    }

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 2, clock: clock.NewFrozenClock(rotationTestEpoch)})
    for index := 0; 4 > index; index++ {
        writeRecords(t, writer, fmt.Sprintf("record-%d\n", index))
    }

    for _, leftover := range append(leftovers, generationPath(logPath, 2)+rotationDroppingSuffix) {
        if _, statErr := os.Stat(leftover); nil == statErr {
            t.Fatalf("expected %s removed", leftover)
        }
    }

    if _, statErr := os.Stat(foreign); nil != statErr {
        t.Fatalf("expected another journal's %s kept", foreign)
    }
}

func TestReadGenerationOrigin_AcceptsOnlyTheWholeDoubleStamp(t *testing.T) {
    lockPath := filepath.Join(t.TempDir(), "application.log.lock")

    for name, content := range map[string]string{
        "one stamp":         "00000000000000000001\n",
        "two stamps differ": "00000000000000000001 00000000000000000002\n",
        "not a number":      "0000000000000000000x 0000000000000000000x\n",
    } {
        if writeErr := os.WriteFile(lockPath, []byte(content), 0o600); nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }

        if _, found := readGenerationOrigin(lockPath); true == found {
            t.Fatalf("%s: expected the content refused", name)
        }
    }

    if writeErr := os.WriteFile(lockPath, []byte(strings.Repeat("garbage ", 32)), 0o600); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    lockFile, openErr := os.OpenFile(lockPath, os.O_RDWR, 0)
    if nil != openErr {
        t.Fatalf("unexpected open error: %v", openErr)
    }
    writeErr := writeGenerationOrigin(lockFile, rotationTestEpoch)
    _ = lockFile.Close()
    if nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    if origin, found := readGenerationOrigin(lockPath); false == found || false == origin.Equal(rotationTestEpoch) {
        t.Fatalf("expected the origin written over a longer content read back, got %s (%t)", origin, found)
    }
}

func TestRotation_AnOriginAFailedRotationOfASiblingPutBackIsFollowedBackwards(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)
    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxAge: time.Hour, maxGenerations: 5, clock: frozenClock})

    writeRecords(t, writer, "first\n")

    rewriteOrigin := func(origin time.Time) {
        lockFile, openErr := os.OpenFile(rotationLockPath(logPath), os.O_RDWR, 0)
        if nil != openErr {
            t.Fatalf("unexpected open error: %v", openErr)
        }
        defer func() { _ = lockFile.Close() }()

        if writeErr := writeGenerationOrigin(lockFile, origin); nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }
    }

    frozenClock.Advance(30 * time.Minute)
    rewriteOrigin(frozenClock.Now())
    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "followed\n")
    rewriteOrigin(rotationTestEpoch)

    frozenClock.Advance(30*time.Minute - rotationFollowInterval)
    writeRecords(t, writer, "due\n")
    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "rotated\n")

    if generations := readGenerations(t, logPath); 2 > len(generations) {
        t.Fatalf("expected the rotation due one MaxAge after the first origin, got %d generations: %q", len(generations)-1, generations)
    }
}

func TestReopenableFileWriter_TwoWritersThatMetAnOriginAheadRotateOnce(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    policy := rotationPolicy{maxAge: time.Hour, maxGenerations: 5, clock: clock.NewFrozenClock(rotationTestEpoch.AddDate(1, 0, 0))}
    ahead, _ := newRotationTestWriter(t, logPath, policy)
    writeRecords(t, ahead, "ahead\n")

    firstClock, secondClock := clock.NewFrozenClock(rotationTestEpoch), clock.NewFrozenClock(rotationTestEpoch)
    policy.clock = firstClock
    first, _ := newRotationTestWriter(t, logPath, policy)
    policy.clock = secondClock
    second, _ := newRotationTestWriter(t, logPath, policy)
    writeRecords(t, first, "a1\n")
    writeRecords(t, second, "b1\n")

    firstClock.Advance(time.Hour + time.Millisecond)
    secondClock.Advance(time.Hour)
    writeRecords(t, first, "a2\n")
    writeRecords(t, second, "b2\n")

    if generations := readGenerations(t, logPath); 2 != len(generations) {
        t.Fatalf("expected one rotation, got %q", generations)
    }
}
