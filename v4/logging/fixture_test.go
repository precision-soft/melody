package logging

import (
    "bytes"
    "compress/gzip"
    "context"
    "fmt"
    "io"
    "log"
    "os"
    "runtime/debug"
    "strconv"
    "strings"
    "sync"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* rotationChildVariable makes the test binary a child writer: "<path>|<child id>|<duration>|<max bytes>|<compress>" */
const rotationChildVariable = "MELODY_LOG_ROTATION_CHILD"

func TestMain(m *testing.M) {
    if childSpecification := os.Getenv(rotationChildVariable); "" != childSpecification {
        os.Exit(runRotationChild(childSpecification))
    }

    os.Exit(m.Run())
}

/* runRotationChild writes numbered records through its own writer until the duration ends and prints how many it wrote */
func runRotationChild(childSpecification string) int {
    fields := strings.Split(childSpecification, "|")
    if 5 != len(fields) {
        fmt.Fprintf(os.Stderr, "malformed %s: %q\n", rotationChildVariable, childSpecification)

        return 2
    }

    duration, durationErr := time.ParseDuration(fields[2])
    maxBytes, maxBytesErr := strconv.ParseInt(fields[3], 10, 64)
    if nil != durationErr || nil != maxBytesErr {
        fmt.Fprintf(os.Stderr, "malformed %s: %q\n", rotationChildVariable, childSpecification)

        return 2
    }

    writer, newErr := newReopenableFileWriterWithPolicy(
        fields[0],
        DefaultLogFileMode,
        DefaultLogDirectoryMode,
        rotationPolicy{maxBytes: maxBytes, compress: "1" == fields[4], clock: clock.NewSystemClock()},
    )
    if nil != newErr {
        fmt.Fprintf(os.Stderr, "child writer: %v\n", newErr)

        return 1
    }

    written := 0
    deadline := time.Now().Add(duration)
    for time.Now().Before(deadline) {
        if _, writeErr := writer.Write([]byte(fmt.Sprintf("child-%s-record-%08d\n", fields[1], written))); nil != writeErr {
            fmt.Fprintf(os.Stderr, "child write: %v\n", writeErr)

            return 1
        }

        written++
        if 0 == written%64 {
            time.Sleep(time.Millisecond)
        }
    }

    if closeErr := writer.CloseWithContext(context.Background()); nil != closeErr {
        fmt.Fprintf(os.Stderr, "child close: %v\n", closeErr)

        return 1
    }

    fmt.Printf("written=%d\n", written)

    return 0
}

type captureLogger struct {
    lastLevel   loggingcontract.Level
    lastMessage string
    lastContext map[string]any
    calls       int
}

func (instance *captureLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.calls++
    instance.lastLevel = level
    instance.lastMessage = message
    instance.lastContext = context
}

func (instance *captureLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *captureLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *captureLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *captureLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *captureLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *captureLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *captureLogger) CauseChainDepth() int {
    return 8
}

var _ loggingcontract.Logger = (*captureLogger)(nil)

type typedNilProbeError struct {
    message string
}

func (instance *typedNilProbeError) Error() string {
    return instance.message
}

func recoveredPanicContext(callback func()) (context exceptioncontract.Context) {
    defer func() {
        if exceptionErr, isExceptionError := recover().(*exception.Error); true == isExceptionError && nil != exceptionErr {
            context = exceptionErr.Context()
        }
    }()

    callback()

    return nil
}

/* the umask is process-wide: no logging test runs in parallel, so setting it here narrows no other test's files */
func withZeroUmask(t *testing.T) {
    t.Helper()

    previousUmask := syscall.Umask(0)
    t.Cleanup(func() { syscall.Umask(previousUmask) })
}

func assertPermission(t *testing.T, path string, expected os.FileMode) {
    t.Helper()

    information, statErr := os.Stat(path)
    if nil != statErr {
        t.Fatalf("unexpected stat error on %s: %v", path, statErr)
    }

    if expected != information.Mode().Perm() {
        t.Fatalf("expected %s at mode %o, got %o", path, expected, information.Mode().Perm())
    }
}

type lockedBuffer struct {
    mutex  sync.Mutex
    buffer bytes.Buffer
}

func (instance *lockedBuffer) Write(payload []byte) (int, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.buffer.Write(payload)
}

func (instance *lockedBuffer) String() string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.buffer.String()
}

func newRotationTestWriter(t *testing.T, logPath string, policy rotationPolicy) (*ReopenableFileWriter, *lockedBuffer) {
    t.Helper()

    writer, newErr := newReopenableFileWriterWithPolicy(logPath, DefaultLogFileMode, DefaultLogDirectoryMode, policy)
    if nil != newErr {
        t.Fatalf("unexpected constructor error: %v", newErr)
    }

    errorOutput := &lockedBuffer{}
    writer.errorOutput = errorOutput
    writer.compressSettle = 0

    t.Cleanup(func() { _ = writer.CloseWithContext(context.Background()) })

    return writer, errorOutput
}

func writeRecords(t *testing.T, writer *ReopenableFileWriter, records ...string) {
    t.Helper()

    for _, record := range records {
        if _, writeErr := writer.Write([]byte(record)); nil != writeErr {
            t.Fatalf("unexpected write error: %v", writeErr)
        }
    }
}

/* readGenerations answers the content of the journal and of each rotated generation, index 0 being the journal, and fails on a gap in the generation numbers */
func readGenerations(t *testing.T, logPath string) []string {
    t.Helper()

    current, readErr := os.ReadFile(logPath)
    if nil != readErr && false == os.IsNotExist(readErr) {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    generations := []string{string(current)}

    for generation := 1; ; generation++ {
        content, found := readGeneration(t, generationPath(logPath, generation))
        if false == found {
            if _, laterFound := readGeneration(t, generationPath(logPath, generation+1)); true == laterFound {
                t.Fatalf("generation %d is missing while %d exists", generation, generation+1)
            }

            return generations
        }

        generations = append(generations, content)
    }
}

func readGeneration(t *testing.T, plainPath string) (string, bool) {
    t.Helper()

    plain, plainErr := os.ReadFile(plainPath)
    if nil == plainErr {
        return string(plain), true
    }

    compressedFile, openErr := os.Open(plainPath + RotationCompressedSuffix)
    if nil != openErr {
        return "", false
    }
    defer func() { _ = compressedFile.Close() }()

    gzipReader, gzipErr := gzip.NewReader(compressedFile)
    if nil != gzipErr {
        t.Fatalf("unexpected gzip error on %s: %v", plainPath, gzipErr)
    }

    content, readErr := io.ReadAll(gzipReader)
    if nil != readErr {
        t.Fatalf("unexpected gzip read error on %s: %v", plainPath, readErr)
    }

    return string(content), true
}

/* countRecords fails on a generation that does not end on a whole record and answers how often each record appears */
func countRecords(t *testing.T, generations []string) map[string]int {
    t.Helper()

    counts := map[string]int{}

    for index, content := range generations {
        if "" == content {
            continue
        }

        if false == strings.HasSuffix(content, "\n") {
            t.Fatalf("generation %d ends inside a record: %q", index, content[max(0, len(content)-40):])
        }

        for _, record := range strings.Split(strings.TrimSuffix(content, "\n"), "\n") {
            counts[record]++
        }
    }

    return counts
}

/* the stack is bounded so a recursion regression ends the binary in milliseconds instead of growing a gigabyte */
func boundTextValueStack() func() {
    previous := debug.SetMaxStack(64 << 20)

    return func() {
        debug.SetMaxStack(previous)
    }
}

func captureStandardLog(callback func()) string {
    buffer := &bytes.Buffer{}

    previousWriter := log.Writer()
    previousFlags := log.Flags()

    log.SetOutput(buffer)
    log.SetFlags(0)

    defer func() {
        log.SetOutput(previousWriter)
        log.SetFlags(previousFlags)
    }()

    callback()

    return buffer.String()
}

type panickingMessageError struct {
}

func (instance *panickingMessageError) Error() string {
    panic("the error message dereferences a nil field")
}
