//go:build unix

package logging

import (
    "context"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
)

/* rotationStressDurationVariable lengthens the several-process run, which the regular suite keeps short */
const rotationStressDurationVariable = "MELODY_LOG_ROTATION_STRESS_DURATION"

func TestReopenableFileWriter_TwoWritersAtTheThresholdRotateOnce(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)
    policy := rotationPolicy{maxBytes: 100, clock: frozenClock}

    first, _ := newRotationTestWriter(t, logPath, policy)

    firstRecord := strings.Repeat("f", 79) + "\n"
    writeRecords(t, first, firstRecord)

    second, _ := newRotationTestWriter(t, logPath, policy)

    renameReached := make(chan struct{})
    renameReleased := make(chan struct{})
    first.rename = func(source string, destination string) error {
        if logPath == source {
            close(renameReached)
            <-renameReleased
        }

        return os.Rename(source, destination)
    }

    thresholdRecord := strings.Repeat("t", 29) + "\n"

    var waitGroup sync.WaitGroup
    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()
        writeRecords(t, first, thresholdRecord)
    }()

    <-renameReached

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()
        writeRecords(t, second, thresholdRecord)
    }()

    time.Sleep(200 * time.Millisecond)
    close(renameReleased)
    waitGroup.Wait()

    generations := readGenerations(t, logPath)
    if 2 != len(generations) {
        t.Fatalf("expected one rotation, got %d generations: %q", len(generations)-1, generations)
    }

    if false == strings.HasPrefix(generations[1], firstRecord) {
        t.Fatalf("expected the first generation to keep the record written before the threshold, got %q", generations[1])
    }

    /* the second writer finds the lock held by the rotation in progress, writes on into the generation being rotated and does not rotate it again */
    if thresholdRecord != generations[0] || firstRecord+thresholdRecord != generations[1] {
        t.Fatalf("expected the rotating writer's record in the fresh journal and the other's in the rotated generation, got %q", generations)
    }
}

func TestReopenableFileWriter_AWriterInAChildProcessFollowsTheRotationWithoutLosingARecord(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    child := startRotationChild(t, logPath, 0, 1500*time.Millisecond, 4096, false)

    writer, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 4096, clock: clock.NewSystemClock()})

    parentWritten := 0
    deadline := time.Now().Add(1500 * time.Millisecond)
    for time.Now().Before(deadline) {
        writeRecords(t, writer, fmt.Sprintf("parent-record-%08d\n", parentWritten))
        parentWritten++
        if 0 == parentWritten%64 {
            time.Sleep(time.Millisecond)
        }
    }

    childWritten := waitRotationChild(t, child)

    counts := countRecords(t, readGenerations(t, logPath))
    assertEveryRecordOnce(t, counts, map[string]int{"parent-record-%08d": parentWritten, "child-0-record-%08d": childWritten})
}

func TestReopenableFileWriter_SeveralProcessesRotateOneJournalWithoutLosingOrSplittingARecord(t *testing.T) {
    duration := 2 * time.Second
    if configured := os.Getenv(rotationStressDurationVariable); "" != configured {
        parsed, parseErr := time.ParseDuration(configured)
        if nil != parseErr {
            t.Fatalf("malformed %s: %v", rotationStressDurationVariable, parseErr)
        }

        duration = parsed
    }

    const processes = 4

    logPath := filepath.Join(t.TempDir(), "application.log")

    children := make([]*rotationChild, 0, processes)
    for childId := 0; processes > childId; childId++ {
        children = append(children, startRotationChild(t, logPath, childId, duration, 256*1024, true))
    }

    expected := map[string]int{}
    total := 0
    for childId, child := range children {
        written := waitRotationChild(t, child)
        expected[fmt.Sprintf("child-%d-record-%%08d", childId)] = written
        total += written
    }

    /* the busy writers keep every generation inside the settle, so a later writer rotates once more after it and compresses the generations the others wrote */
    time.Sleep(rotationCompressSettle)

    tail, _ := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 256 * 1024, compress: true, clock: clock.NewSystemClock()})
    tail.compressSettle = rotationCompressSettle

    /* 16384 records of 21 bytes pass MaxBytes at least once */
    const tailWritten = 16384
    for index := 0; tailWritten > index; index++ {
        writeRecords(t, tail, fmt.Sprintf("tail-record-%08d\n", index))
    }

    if closeErr := tail.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    expected["tail-record-%08d"] = tailWritten

    generations := readGenerations(t, logPath)
    counts := countRecords(t, generations)
    assertEveryRecordOnce(t, counts, expected)

    compressed := 0
    for generation := 1; len(generations) > generation; generation++ {
        if _, statErr := os.Stat(generationPath(logPath, generation) + RotationCompressedSuffix); nil == statErr {
            compressed++
        }
    }

    t.Logf("processes=%d duration=%s records=%d generations=%d compressed=%d", processes, duration, total, len(generations)-1, compressed)

    if 2 > len(generations)-1 {
        t.Fatalf("expected the processes to rotate the journal, got %d generations", len(generations)-1)
    }

    if 0 == compressed {
        t.Fatalf("expected the generations the other processes wrote compressed, got none of %d", len(generations)-1)
    }
}

type rotationChild struct {
    command *exec.Cmd
    output  *strings.Builder
}

func startRotationChild(t *testing.T, logPath string, childId int, duration time.Duration, maxBytes int64, compress bool) *rotationChild {
    t.Helper()

    compressFlag := "0"
    if true == compress {
        compressFlag = "1"
    }

    command := exec.Command(os.Args[0], "-test.run=^$")
    command.Env = append(os.Environ(), rotationChildVariable+"="+strings.Join([]string{logPath, strconv.Itoa(childId), duration.String(), strconv.FormatInt(maxBytes, 10), compressFlag}, "|"))

    output := &strings.Builder{}
    command.Stdout = output
    command.Stderr = output

    if startErr := command.Start(); nil != startErr {
        t.Fatalf("unexpected child start error: %v", startErr)
    }

    return &rotationChild{command: command, output: output}
}

func waitRotationChild(t *testing.T, child *rotationChild) int {
    t.Helper()

    if waitErr := child.command.Wait(); nil != waitErr {
        t.Fatalf("child writer failed: %v: %s", waitErr, child.output.String())
    }

    for _, line := range strings.Split(child.output.String(), "\n") {
        if countText, found := strings.CutPrefix(line, "written="); true == found {
            written, parseErr := strconv.Atoi(countText)
            if nil != parseErr {
                t.Fatalf("unexpected child count %q", countText)
            }

            return written
        }
    }

    t.Fatalf("the child writer reported no count: %s", child.output.String())

    return 0
}

func assertEveryRecordOnce(t *testing.T, counts map[string]int, expected map[string]int) {
    t.Helper()

    total := 0
    for format, written := range expected {
        total += written
        for index := 0; written > index; index++ {
            record := fmt.Sprintf(format, index)
            if 1 != counts[record] {
                t.Fatalf("expected %s once, found %d times", record, counts[record])
            }
        }
    }

    if total != len(counts) {
        t.Fatalf("expected %d distinct records, got %d", total, len(counts))
    }
}

func TestReopenableFileWriter_AWriteDueForRotationDoesNotWaitForAHeldLock(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: frozenClock})

    holder, lockErr := acquireRotationLock(rotationLockPath(logPath), DefaultLogFileMode, true)
    if nil != lockErr {
        t.Fatalf("unexpected lock error: %v", lockErr)
    }

    written := make(chan struct{})
    go func() {
        defer close(written)
        writeRecords(t, writer, "record-0\n", "record-1\n", "record-2\n")
    }()

    select {
    case <-written:
    case <-time.After(2 * time.Second):
        _ = holder.Close()
        t.Fatalf("expected the writes to pass a held rotation lock")
    }

    if generations := readGenerations(t, logPath); 1 != len(generations) || "" != errorOutput.String() {
        t.Fatalf("expected the rotation postponed without a report, got %q, %q", generations, errorOutput.String())
    }

    _ = holder.Close()
    frozenClock.Advance(rotationFollowInterval)
    writeRecords(t, writer, "record-3\n")

    if generations := readGenerations(t, logPath); 2 != len(generations) || "record-3\n" != generations[0] {
        t.Fatalf("expected the postponed rotation once the lock is free, got %q", generations)
    }
}

func TestAcquireRotationLock_AGrantOnALockFileNoLongerAtThePathIsTakenAgain(t *testing.T) {
    lockPath := filepath.Join(t.TempDir(), "application.log.lock")

    first, firstErr := acquireRotationLock(lockPath, DefaultLogFileMode, true)
    if nil != firstErr {
        t.Fatalf("unexpected lock error: %v", firstErr)
    }

    granted := make(chan *os.File, 1)
    go func() {
        waiting, waitingErr := acquireRotationLock(lockPath, DefaultLogFileMode, true)
        if nil != waitingErr {
            t.Errorf("unexpected lock error: %v", waitingErr)
        }
        granted <- waiting
    }()

    time.Sleep(100 * time.Millisecond)

    if removeErr := os.Remove(lockPath); nil != removeErr {
        t.Fatalf("unexpected remove error: %v", removeErr)
    }

    replacement, replacementErr := acquireRotationLock(lockPath, DefaultLogFileMode, false)
    if nil != replacementErr {
        t.Fatalf("unexpected lock error on the replaced lock file: %v", replacementErr)
    }

    _ = first.Close()

    select {
    case waiting := <-granted:
        _ = waiting.Close()
        _ = replacement.Close()
        t.Fatalf("expected the waiter refused the lock on the removed file while the path's lock is held")
    case <-time.After(300 * time.Millisecond):
    }

    _ = replacement.Close()

    select {
    case waiting := <-granted:
        _ = waiting.Close()
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the waiter granted once the path's lock is free")
    }
}

func TestReopenableFileWriter_ACloseDoesNotWaitForACompressionLockAnotherHolderKeeps(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, compress: true, clock: clock.NewFrozenClock(rotationTestEpoch)})

    var holder *os.File
    holderTaken := make(chan struct{})
    var takeOnce sync.Once
    writer.beforeCompress = func() {
        takeOnce.Do(func() {
            var lockErr error
            holder, lockErr = acquireRotationLock(rotationLockPath(logPath), DefaultLogFileMode, true)
            if nil != lockErr {
                t.Errorf("unexpected lock error: %v", lockErr)
            }
            close(holderTaken)
        })
    }
    defer func() {
        if nil != holder {
            _ = holder.Close()
        }
    }()

    writeRecords(t, writer, "record-1\n", "record-2\n", "record-3\n")

    select {
    case <-holderTaken:
    case <-time.After(5 * time.Second):
        t.Fatalf("expected a rotation to start a compression")
    }

    closed := make(chan error, 1)
    go func() { closed <- writer.CloseWithContext(context.Background()) }()

    select {
    case closeErr := <-closed:
        if nil != closeErr {
            t.Fatalf("unexpected close error: %v", closeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the close not to wait for a compression lock another holder keeps")
    }

    if "" != errorOutput.String() {
        t.Fatalf("expected a busy lock to leave the generations plain without a report, got %q", errorOutput.String())
    }
}

func TestReopenableFileWriter_ARotationPostponedForOverAMinuteIsReportedOnce(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")
    frozenClock := clock.NewFrozenClock(rotationTestEpoch)

    writer, errorOutput := newRotationTestWriter(t, logPath, rotationPolicy{maxBytes: 10, maxGenerations: 5, clock: frozenClock})

    holder, lockErr := acquireRotationLock(rotationLockPath(logPath), DefaultLogFileMode, true)
    if nil != lockErr {
        t.Fatalf("unexpected lock error: %v", lockErr)
    }
    defer func() { _ = holder.Close() }()

    writeRecords(t, writer, "record-0\n", "record-1\n")
    frozenClock.Advance(rotationHeldReportAfter / 2)
    writeRecords(t, writer, "record-2\n")

    if "" != errorOutput.String() {
        t.Fatalf("expected no report within the first minute, got %q", errorOutput.String())
    }

    frozenClock.Advance(rotationHeldReportAfter / 2)
    writeRecords(t, writer, "record-3\n")
    frozenClock.Advance(rotationHeldReportAfter / 2)
    writeRecords(t, writer, "record-4\n")

    if 1 != strings.Count(errorOutput.String(), "postponed") {
        t.Fatalf("expected one report for the held lock, got %q", errorOutput.String())
    }
}
