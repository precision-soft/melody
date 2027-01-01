package logging

import (
    "bufio"
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "os"
    "sort"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func testNewJsonLogger() (loggingcontract.Logger, *bytes.Buffer) {
    buffer := &bytes.Buffer{}

    return NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo}), buffer
}

func testNewJsonLoggerWithMinLevel(minLevel loggingcontract.Level) (loggingcontract.Logger, *bytes.Buffer) {
    buffer := &bytes.Buffer{}

    return NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: minLevel}), buffer
}

/* the encoder escapes the markers' angle brackets, so the expectation is asked of the encoder */
func testEncodedJsonString(t *testing.T, value string) string {
    t.Helper()

    encoded, err := json.Marshal(value)
    if nil != err {
        t.Fatalf("could not encode %q: %v", value, err)
    }

    return string(encoded)
}

func TestJsonLogger_WritesJsonLine(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Info(
        "hello",
        map[string]any{
            "requestId": "r1",
        },
    )

    scanner := bufio.NewScanner(buffer)
    if false == scanner.Scan() {
        t.Fatalf("expected one log line")
    }

    var payload map[string]any
    err := json.Unmarshal(scanner.Bytes(), &payload)
    if nil != err {
        t.Fatalf("invalid json: %v", err)
    }

    message, ok := payload["message"].(string)
    if false == ok {
        t.Fatalf("missing message")
    }
    if "hello" != message {
        t.Fatalf("unexpected message: %s", message)
    }

    context, ok := payload["context"].(map[string]any)
    if false == ok {
        t.Fatalf("missing context")
    }

    if "r1" != context["requestId"] {
        t.Fatalf("unexpected context value")
    }
}

func TestJsonLogger_MinLevelFilters(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelError)

    logger.Info("info", nil)
    logger.Error("error", nil)

    scanner := bufio.NewScanner(buffer)

    if false == scanner.Scan() {
        t.Fatalf("expected at least one log line")
    }

    var payload map[string]any
    err := json.Unmarshal(scanner.Bytes(), &payload)
    if nil != err {
        t.Fatalf("invalid json: %v", err)
    }

    message, ok := payload["message"].(string)
    if false == ok {
        t.Fatalf("missing message")
    }
    if "error" != message {
        t.Fatalf("expected only error message")
    }

    if true == scanner.Scan() {
        t.Fatalf("expected only one line due to filter")
    }
}

func decodeJsonLine(t *testing.T, line string) map[string]any {
    t.Helper()

    var data map[string]any
    err := json.Unmarshal([]byte(line), &data)
    if nil != err {
        t.Fatalf("invalid json: %v", err)
    }
    return data
}

func TestJsonLogger_Info_WritesJsonWithMessageAndLevel(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelInfo)

    logger.Info("hello", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 1 != len(lines) {
        t.Fatalf("expected one log line")
    }

    data := decodeJsonLine(t, lines[0])

    if "info" != data["level"] {
        t.Fatalf("unexpected level")
    }
    if "hello" != data["message"] {
        t.Fatalf("unexpected message")
    }
}

func TestJsonLogger_LevelFiltering(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelWarning)

    logger.Info("info", nil)
    logger.Warning("warn", nil)
    logger.Error("error", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 2 != len(lines) {
        t.Fatalf("expected 2 log lines")
    }

    first := decodeJsonLine(t, lines[0])
    second := decodeJsonLine(t, lines[1])

    if "warning" != first["level"] {
        t.Fatalf("unexpected level")
    }
    if "error" != second["level"] {
        t.Fatalf("unexpected level")
    }
}

func TestNewJsonLogger_PanicsWhenOutputIsNil(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    _ = NewJsonLogger(nil, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})
}

func TestNewJsonLogger_PanicsWhenLevelIsInvalid(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    _ = NewJsonLogger(&bytes.Buffer{}, JsonLoggerConfig{MinLevel: loggingcontract.Level("invalid")})
}

type testWriteCloser struct {
    buffer bytes.Buffer
    closed bool
}

func (instance *testWriteCloser) Write(data []byte) (int, error) {
    return instance.buffer.Write(data)
}

func (instance *testWriteCloser) Close() error {
    instance.closed = true
    return nil
}

func TestJsonLogger_EmptyContextDoesNotBreak(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    logger.Info("msg", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 1 != len(lines) {
        t.Fatalf("expected one line")
    }

    data := decodeJsonLine(t, lines[0])

    if "msg" != data["message"] {
        t.Fatalf("unexpected message")
    }
}

func TestJsonLogger_NormalizesErrorToString(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelInfo)

    logger.Log(
        loggingcontract.LevelError,
        "test",
        map[string]any{
            "error": errors.New("boom"),
        },
    )

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 1 != len(lines) {
        t.Fatalf("expected one log line")
    }

    data := decodeJsonLine(t, lines[0])

    context, ok := data["context"].(map[string]any)
    if false == ok {
        t.Fatalf("missing context")
    }

    err, ok := context["error"].(string)
    if false == ok {
        t.Fatalf("expected err to be string")
    }

    if "boom" != err {
        t.Fatalf("unexpected err value: %s", err)
    }
}

func TestJsonLogger_CustomLevelLabels(t *testing.T) {
    buffer := &bytes.Buffer{}

    customLabels := loggingcontract.LevelLabels{
        loggingcontract.LevelDebug:     loggingcontract.LevelLabelFromInt(100),
        loggingcontract.LevelInfo:      loggingcontract.LevelLabelFromInt(200),
        loggingcontract.LevelWarning:   loggingcontract.LevelLabelFromInt(300),
        loggingcontract.LevelError:     loggingcontract.LevelLabelFromInt(400),
        loggingcontract.LevelEmergency: loggingcontract.LevelLabelFromInt(500),
    }

    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug, Labels: customLabels})

    logger.Debug("d", nil)
    logger.Info("i", nil)
    logger.Warning("w", nil)
    logger.Error("e", nil)
    logger.Emergency("em", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 5 != len(lines) {
        t.Fatalf("expected 5 log lines, got %d", len(lines))
    }

    expected := []float64{100, 200, 300, 400, 500}
    for i, line := range lines {
        data := decodeJsonLine(t, line)
        level, ok := data["level"].(float64)
        if false == ok {
            t.Fatalf("line %d: level is not a number: %v", i, data["level"])
        }
        if expected[i] != level {
            t.Fatalf("line %d: expected level %v, got %v", i, expected[i], level)
        }
    }
}

func TestJsonLogger_ConcurrentWritesAreSerializedIntoCompleteLines(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    var waitGroup sync.WaitGroup

    writerCount := 16
    messagesPerWriter := 100

    for writerIndex := 0; writerIndex < writerCount; writerIndex++ {
        waitGroup.Add(1)
        go func(writerId int) {
            defer waitGroup.Done()
            for iteration := 0; iteration < messagesPerWriter; iteration++ {
                logger.Info(
                    "concurrent write",
                    map[string]any{
                        "writerId":  writerId,
                        "iteration": iteration,
                    },
                )
            }
        }(writerIndex)
    }

    waitGroup.Wait()

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    expectedLines := writerCount * messagesPerWriter

    if expectedLines != len(lines) {
        t.Fatalf("expected %d log lines, got %d", expectedLines, len(lines))
    }

    for index, line := range lines {
        var payload map[string]any
        err := json.Unmarshal([]byte(line), &payload)
        if nil != err {
            t.Fatalf("line %d is not valid json: %v", index, err)
        }

        if "concurrent write" != payload["message"] {
            t.Fatalf("line %d: unexpected message: %v", index, payload["message"])
        }
    }
}

func TestJsonLogger_FallbackOnMarshalError(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelInfo)

    logger.Log(
        loggingcontract.LevelError,
        "test",
        map[string]any{
            "bad": make(chan int),
        },
    )

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 1 != len(lines) {
        t.Fatalf("expected one log line")
    }

    data := decodeJsonLine(t, lines[0])

    marshalErrorValue, ok := data["marshalError"].(string)
    if false == ok {
        t.Fatalf("expected marshalError in fallback payload")
    }

    if "" == marshalErrorValue {
        t.Fatalf("expected non-empty marshalError value")
    }

    message, ok := data["message"].(string)
    if false == ok {
        t.Fatalf("missing message")
    }
    if "test" != message {
        t.Fatalf("unexpected message: %s", message)
    }

    level, ok := data["level"].(string)
    if false == ok {
        t.Fatalf("missing level")
    }
    if "error" != level {
        t.Fatalf("unexpected level: %s", level)
    }

    timeValue, ok := data["time"].(string)
    if false == ok {
        t.Fatalf("missing time in fallback payload")
    }
    if _, parseErr := time.Parse(time.RFC3339, timeValue); nil != parseErr {
        t.Fatalf("fallback time is not valid RFC3339: %v", parseErr)
    }
}

type statefulProbeWriter struct {
    lines  []string
    closed bool
}

func (instance *statefulProbeWriter) Write(payload []byte) (int, error) {
    instance.lines = append(instance.lines, string(payload))

    return len(payload), nil
}

func (instance *statefulProbeWriter) Close() error {
    instance.closed = true

    return nil
}

func TestJsonLogger_CloseIsSynchronizedWithConcurrentWrites(t *testing.T) {
    writer := &statefulProbeWriter{}
    logger := NewJsonLogger(writer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})

    var waitGroup sync.WaitGroup
    waitGroup.Add(2)

    go func() {
        defer waitGroup.Done()

        for iteration := 0; iteration < 500; iteration++ {
            logger.Info("message", nil)
        }
    }()

    go func() {
        defer waitGroup.Done()

        closeable, isCloseable := logger.(interface {
            CloseWithContext(closeContext context.Context) error
        })
        if false == isCloseable {
            t.Errorf("expected the json logger to be closeable, got %T", logger)

            return
        }

        if closeErr := closeable.CloseWithContext(t.Context()); nil != closeErr {
            t.Errorf("unexpected close error: %v", closeErr)
        }
    }()

    waitGroup.Wait()

    if false == writer.closed {
        t.Fatal("expected the writer closed")
    }
}

func TestJsonLogger_WritesAreDroppedAfterClose(t *testing.T) {
    writer := &statefulProbeWriter{}
    logger := NewJsonLogger(writer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})

    logger.Info("before", nil)

    closeable, isCloseable := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if false == isCloseable {
        t.Fatalf("expected the logger to be closeable")
    }

    if closeErr := closeable.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    logger.Info("after", nil)

    if 1 != len(writer.lines) {
        t.Fatalf("expected only the pre-close line to be written, got %d", len(writer.lines))
    }

    if false == strings.Contains(writer.lines[0], "before") {
        t.Fatalf("unexpected written line: %s", writer.lines[0])
    }
}

func TestJsonLogger_ClosedReportsOnlyAReallyClosedWriter(t *testing.T) {
    file, createErr := os.CreateTemp(t.TempDir(), "melody-json-logger-*.log")
    if nil != createErr {
        t.Fatalf("unexpected temp file error: %v", createErr)
    }

    fileLogger := NewJsonLogger(file, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    closedChecker, isChecker := fileLogger.(interface{ Closed() bool })
    if false == isChecker {
        t.Fatalf("expected the json logger to report closedness")
    }

    if true == closedChecker.Closed() {
        t.Fatalf("expected an open logger to report not closed")
    }

    closer, isCloser := fileLogger.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if false == isCloser {
        t.Fatalf("expected the json logger to be closable")
    }

    if closeErr := closer.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == closedChecker.Closed() {
        t.Fatalf("expected a closed file-backed logger to report closed")
    }

    consoleLogger := NewJsonLogger(os.Stderr, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    consoleCloser := consoleLogger.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if closeErr := consoleCloser.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected console close error: %v", closeErr)
    }

    consoleChecker := consoleLogger.(interface{ Closed() bool })
    if true == consoleChecker.Closed() {
        t.Fatalf("expected the console logger to stay open and report not closed")
    }
}

func TestJsonLogger_NormalizesTypedNilErrorToNull(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error(
        "record",
        map[string]any{
            "cause": (*typedNilProbeError)(nil),
        },
    )

    data := decodeJsonLine(t, strings.TrimSpace(buffer.String()))

    context, isMap := data["context"].(map[string]any)
    if false == isMap {
        t.Fatalf("expected context in the record")
    }

    causeValue, hasCause := context["cause"]
    if false == hasCause || nil != causeValue {
        t.Fatalf("expected the typed-nil cause to render as null, got %v", causeValue)
    }
}

func TestJsonLogger_NormalizesNestedErrors(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error(
        "record",
        map[string]any{
            "details": map[string]any{
                "dbErr": errors.New("no rows"),
            },
            "chain": []map[string]any{
                {"linkErr": errors.New("link failed")},
            },
            "values": []any{errors.New("element failed")},
        },
    )

    line := strings.TrimSpace(buffer.String())
    data := decodeJsonLine(t, line)

    context, isMap := data["context"].(map[string]any)
    if false == isMap {
        t.Fatalf("expected context in the record")
    }

    details, isDetails := context["details"].(map[string]any)
    if false == isDetails || "no rows" != details["dbErr"] {
        t.Fatalf("expected the nested error message, got %v", context["details"])
    }

    if true == strings.Contains(line, "{}") {
        t.Fatalf("expected no empty-object rendering of an error, got %s", line)
    }
}

func TestJsonLogger_FallbackKeepsTheContextAsText(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelInfo)

    logger.Error(
        "record",
        map[string]any{
            "bad":     make(chan int),
            "service": "the-culprit",
        },
    )

    data := decodeJsonLine(t, strings.TrimSpace(buffer.String()))

    contextText, isString := data["context"].(string)
    if false == isString {
        t.Fatalf("expected the fallback to carry the context as text, got %T", data["context"])
    }

    if false == strings.Contains(contextText, "the-culprit") {
        t.Fatalf("expected the surviving keys in the fallback context, got %s", contextText)
    }
}

type gatedProbeWriter struct {
    entered chan struct{}
    release chan struct{}
}

func (instance *gatedProbeWriter) Write(payload []byte) (int, error) {
    close(instance.entered)
    <-instance.release

    return len(payload), nil
}

func TestJsonLogger_ClosedAnswersWhileAWriteIsInFlight(t *testing.T) {
    writer := &gatedProbeWriter{
        entered: make(chan struct{}),
        release: make(chan struct{}),
    }

    logger := NewJsonLogger(writer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    go func() {
        logger.Info("stalled record", nil)
    }()

    <-writer.entered

    answered := make(chan bool, 1)
    go func() {
        closedChecker := logger.(interface{ Closed() bool })
        answered <- closedChecker.Closed()
    }()

    select {
    case isClosed := <-answered:
        if true == isClosed {
            t.Fatalf("expected the stalled logger to report open")
        }

    case <-time.After(2 * time.Second):
        t.Fatalf("expected Closed to answer while the write is in flight")
    }

    close(writer.release)
}

func TestJsonLogger_CloseClosesAFileOpenedOnTheConsolePath(t *testing.T) {
    file, openErr := os.OpenFile("/dev/stdout", os.O_WRONLY|os.O_APPEND, 0644)
    if nil != openErr {
        t.Skipf("cannot open /dev/stdout in this environment: %v", openErr)
    }

    logger := NewJsonLogger(file, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    closer := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if closeErr := closer.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    closedChecker := logger.(interface{ Closed() bool })
    if false == closedChecker.Closed() {
        t.Fatalf("expected the opened descriptor to be really closed")
    }
}

func TestNewJsonLogger_CopiesTheLabels(t *testing.T) {
    labels := loggingcontract.LevelLabels{
        loggingcontract.LevelError: loggingcontract.LevelLabelFromString("custom-error"),
    }

    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo, Labels: labels})

    labels[loggingcontract.LevelError] = loggingcontract.LevelLabelFromString("mutated-error")

    logger.Error("record", nil)

    if false == strings.Contains(buffer.String(), "custom-error") {
        t.Fatalf("expected the label the logger was built with, got %s", buffer.String())
    }
}

func TestNewJsonLogger_ALabelTheCallerAddsLaterIsNotRead(t *testing.T) {
    labels := loggingcontract.LevelLabels{
        loggingcontract.LevelError: loggingcontract.LevelLabelFromString("custom-error"),
    }

    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo, Labels: labels})

    labels[loggingcontract.Level("audit")] = loggingcontract.LevelLabelFromString("added-later")

    logger.Log(loggingcontract.Level("audit"), "record", nil)

    if true == strings.Contains(buffer.String(), "added-later") || false == strings.Contains(buffer.String(), `"level":"audit"`) {
        t.Fatalf("expected the raw level as the label, not one added to the caller's map, got %s", buffer.String())
    }
}

type marshalingProbeError struct {
    detail string
}

func (instance *marshalingProbeError) Error() string {
    return "flattened"
}

func (instance *marshalingProbeError) MarshalJSON() ([]byte, error) {
    return json.Marshal(map[string]string{"detail": instance.detail})
}

func TestJsonLogger_ErrorImplementingMarshalerRendersStructurally(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error(
        "record",
        map[string]any{
            "structured": &marshalingProbeError{detail: "field level"},
            "plain":      errors.New("plain failure"),
        },
    )

    data := decodeJsonLine(t, strings.TrimSpace(buffer.String()))

    context, isMap := data["context"].(map[string]any)
    if false == isMap {
        t.Fatalf("expected context in the record")
    }

    structured, isStructured := context["structured"].(map[string]any)
    if false == isStructured || "field level" != structured["detail"] {
        t.Fatalf("expected the marshaler error rendered structurally, got %v", context["structured"])
    }

    if "plain failure" != context["plain"] {
        t.Fatalf("expected the plain error rendered as its message, got %v", context["plain"])
    }
}

func TestJsonLogger_UnknownLevelIsWeighedAsError(t *testing.T) {
    logger, buffer := testNewJsonLoggerWithMinLevel(loggingcontract.LevelInfo)

    logger.Log(loggingcontract.Level(""), "empty level record", nil)
    logger.Log(loggingcontract.LevelUnknown, "unknown level record", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
    if 2 != len(lines) {
        t.Fatalf("expected both unknown-level records to survive the threshold, got %d lines: %s", len(lines), buffer.String())
    }

    firstRecord := decodeJsonLine(t, lines[0])
    if "" != firstRecord["level"] {
        t.Fatalf("expected the raw empty level in the record, got %v", firstRecord["level"])
    }

    secondRecord := decodeJsonLine(t, lines[1])
    if "unknown" != secondRecord["level"] {
        t.Fatalf("expected the raw unknown level in the record, got %v", secondRecord["level"])
    }
}

func TestJsonLogger_TimestampCarriesSubSecondPrecision(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Info("first", nil)
    logger.Info("second", nil)
    logger.Info("third", nil)

    lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")

    for _, line := range lines {
        data := decodeJsonLine(t, line)

        timeValue, isString := data["time"].(string)
        if false == isString {
            t.Fatalf("expected a time value")
        }

        if _, parseErr := time.Parse(jsonLogTimestampLayout, timeValue); nil != parseErr {
            t.Fatalf("expected a stamp in the nine-digit layout, got %q: %v", timeValue, parseErr)
        }

        dot := strings.LastIndex(timeValue, ".")
        if -1 == dot {
            t.Fatalf("expected a sub-second fraction on every stamp, got %q", timeValue)
        }

        fraction := timeValue[dot+1:]
        zone := strings.IndexAny(fraction, "Z+-")
        if -1 == zone || 9 != zone {
            t.Fatalf("expected a nine-digit fraction on every stamp, got %q", timeValue)
        }
    }
}

func TestJsonLogger_Close_IsIdempotent(t *testing.T) {
    file, createErr := os.CreateTemp(t.TempDir(), "melody-json-logger-*.log")
    if nil != createErr {
        t.Fatalf("unexpected temp file error: %v", createErr)
    }

    logger := NewJsonLogger(file, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    closer := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    })

    if closeErr := closer.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if closeErr := closer.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("expected the second close to be a no-op, got %v", closeErr)
    }

    if false == logger.(interface{ Closed() bool }).Closed() {
        t.Fatalf("expected the logger to report itself closed")
    }
}

func TestJsonLogger_Close_WithANonClosableWriter_KeepsTheLoggerAlive(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    closer := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    })

    if closeErr := closer.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if true == logger.(interface{ Closed() bool }).Closed() {
        t.Fatalf("expected a logger over a non-closable writer to stay open")
    }

    logger.Error("after the close", nil)

    if false == strings.Contains(buffer.String(), "after the close") {
        t.Fatalf("expected the record to still be written, got %q", buffer.String())
    }
}

func TestJsonLogger_NestedContextTypedMap_IsNormalizedLikeAPlainMap(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error(
        "message",
        loggingcontract.Context{
            "nested": loggingcontract.Context{
                "cause": errors.New("the nested cause"),
            },
        },
    )

    record := map[string]any{}
    if unmarshalErr := json.Unmarshal(buffer.Bytes(), &record); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v for %q", unmarshalErr, buffer.String())
    }

    context, isMap := record["context"].(map[string]any)
    if false == isMap {
        t.Fatalf("unexpected context shape: %v", record["context"])
    }

    nested, isNestedMap := context["nested"].(map[string]any)
    if false == isNestedMap {
        t.Fatalf("expected the nested context to be rendered as an object, got %v", context["nested"])
    }

    if "the nested cause" != nested["cause"] {
        t.Fatalf("expected the nested error to render as its message, got %v", nested["cause"])
    }
}

func TestJsonLogger_NilContextValue_RendersAsNull(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error("message", loggingcontract.Context{"missing": nil})

    if false == strings.Contains(buffer.String(), `"missing":null`) {
        t.Fatalf("expected a null value, got %q", buffer.String())
    }
}

func TestJsonLogger_ContextDepthBound_IsAppliedExactlyWhereItIsDeclared(t *testing.T) {
    buildNestedContext := func(depth int) loggingcontract.Context {
        nested := any(map[string]any{"cause": errors.New("at the bound")})

        for level := 0; level < depth; level++ {
            nested = map[string]any{"level": nested}
        }

        return loggingcontract.Context{"root": nested}
    }

    logger, buffer := testNewJsonLogger()
    logger.Error("message", buildNestedContext(normalizeJsonContextDefaultDepth-2))

    if false == strings.Contains(buffer.String(), `"cause":"at the bound"`) {
        t.Fatalf("expected the error just above the bound to render as its message, got %q", buffer.String())
    }

    logger, buffer = testNewJsonLogger()
    logger.Error("message", buildNestedContext(normalizeJsonContextDefaultDepth-1))

    if false == strings.Contains(buffer.String(), `"cause":"at the bound"`) {
        t.Fatalf("expected the error at the floor to render as its message, got %q", buffer.String())
    }

    logger, buffer = testNewJsonLogger()
    logger.Error("message", buildNestedContext(normalizeJsonContextDefaultDepth))

    if false == strings.Contains(buffer.String(), `"level":`+testEncodedJsonString(t, normalizeJsonContextDepthMarker)) {
        t.Fatalf("expected the container below the bound to be replaced by the depth marker, got %q", buffer.String())
    }

    if true == strings.Contains(buffer.String(), `"cause":{}`) {
        t.Fatalf("expected no unwalked container to reach the encoder, got %q", buffer.String())
    }
}

type testForeignContext map[string]any

type testForeignList []any

type testSelfTypedTree map[string]testSelfTypedTree

type testSelfTypedList []testSelfTypedList

type testDefinedContextKey string

func TestJsonLogger_ACyclicContextRendersTheCycleMarkerInsteadOfTakingTheProcessDown(t *testing.T) {
    selfNamingMap := map[string]any{"name": "outer"}
    selfNamingMap["self"] = selfNamingMap

    selfNamingContext := loggingcontract.Context{"name": "typed"}
    selfNamingContext["self"] = selfNamingContext

    selfNamingSlice := make([]any, 2)
    selfNamingSlice[0] = "first"
    selfNamingSlice[1] = selfNamingSlice

    selfNamingForeignMap := testForeignContext{"name": "foreign"}
    selfNamingForeignMap["self"] = selfNamingForeignMap

    selfNamingForeignSlice := make(testForeignList, 2)
    selfNamingForeignSlice[0] = "first"
    selfNamingForeignSlice[1] = selfNamingForeignSlice

    selfTypedTree := testSelfTypedTree{}
    selfTypedTree["self"] = selfTypedTree

    selfTypedList := make(testSelfTypedList, 1)
    selfTypedList[0] = selfTypedList

    selfNamingDefinedKeyMap := map[testDefinedContextKey]any{"name": "defined key"}
    selfNamingDefinedKeyMap["self"] = selfNamingDefinedKeyMap

    testCases := []struct {
        name  string
        value any
    }{
        {name: "a plain map holding itself", value: selfNamingMap},
        {name: "a defined context type holding itself", value: selfNamingContext},
        {name: "a slice holding itself", value: selfNamingSlice},
        {name: "a foreign defined map type holding itself", value: selfNamingForeignMap},
        {name: "a foreign defined slice type holding itself", value: selfNamingForeignSlice},
        {name: "a map type of its own elements holding itself", value: selfTypedTree},
        {name: "a slice type of its own elements holding itself", value: selfTypedList},
        {name: "a map with a defined string key holding itself", value: selfNamingDefinedKeyMap},
    }

    for _, testCase := range testCases {
        t.Run(testCase.name, func(t *testing.T) {
            logger, buffer := testNewJsonLogger()
            logger.Error("failure", loggingcontract.Context{"detail": testCase.value})

            rendered := buffer.String()
            if false == strings.Contains(rendered, testEncodedJsonString(t, normalizeJsonContextCycleMarker)) {
                t.Fatalf("expected the cycle to render as the marker, got %q", rendered)
            }

            if false == strings.Contains(rendered, `"message":"failure"`) {
                t.Fatalf("expected the record to keep its message, got %q", rendered)
            }

            if true == strings.Contains(rendered, "marshalError") {
                t.Fatalf("expected the encoder to succeed rather than fall back, got %q", rendered)
            }
        })
    }
}

func TestJsonLogger_AContextNamingOneMapTwiceRendersItBothTimes(t *testing.T) {
    shared := map[string]any{"shared": "value"}

    logger, buffer := testNewJsonLogger()
    logger.Error("message", loggingcontract.Context{"first": shared, "second": shared})

    rendered := buffer.String()
    if true == strings.Contains(rendered, testEncodedJsonString(t, normalizeJsonContextCycleMarker)) {
        t.Fatalf("expected two sibling references to render whole, got %q", rendered)
    }

    if 2 != strings.Count(rendered, `"shared":"value"`) {
        t.Fatalf("expected the shared map to render under both keys, got %q", rendered)
    }
}

type failingJsonLogWriter struct {
    writeCount int
}

func (instance *failingJsonLogWriter) Write(payload []byte) (int, error) {
    instance.writeCount = instance.writeCount + 1

    return 0, errors.New("no space left on device")
}

func TestJsonLogger_TheFirstFailedWriteIsEchoedOnStderrExactlyOnce(t *testing.T) {
    originalStderr := os.Stderr

    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    os.Stderr = writer

    output := &failingJsonLogWriter{}
    logger := NewJsonLogger(output, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    logger.Info("one", nil)
    logger.Info("two", nil)
    logger.Error("three", nil)

    writer.Close()
    os.Stderr = originalStderr

    echoed, readErr := io.ReadAll(reader)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if 3 != output.writeCount {
        t.Fatalf("expected the logger to keep trying its own output, got %d writes", output.writeCount)
    }

    if false == strings.Contains(string(echoed), "no space left on device") {
        t.Fatalf("expected the silenced journal to be reported on stderr, got %q", string(echoed))
    }

    if 1 != strings.Count(string(echoed), "melody: the json logger failed to write") {
        t.Fatalf("expected exactly one echo for a logger that fails on every record, got %q", string(echoed))
    }
}

func TestJsonLogger_TheEchoIsSkippedWhenTheOutputIsStderrItself(t *testing.T) {
    originalStderr := os.Stderr

    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    os.Stderr = writer

    logger := &jsonLogger{writeSlot: make(chan struct{}, 1), output: os.Stderr}
    logger.reportWriteFailure(errors.New("no space left on device"))

    writer.Close()
    os.Stderr = originalStderr

    echoed, readErr := io.ReadAll(reader)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if 0 != len(echoed) {
        t.Fatalf("expected no second attempt at the destination that just refused the first, got %q", string(echoed))
    }
}

type blockingOrderedWriter struct {
    mutex        sync.Mutex
    written      [][]byte
    firstWriteAt chan struct{}
    release      chan struct{}
    blocked      bool
}

func (instance *blockingOrderedWriter) Write(payload []byte) (int, error) {
    instance.mutex.Lock()
    copied := make([]byte, len(payload))
    copy(copied, payload)
    instance.written = append(instance.written, copied)
    shouldBlock := false == instance.blocked
    instance.blocked = true
    instance.mutex.Unlock()

    if true == shouldBlock {
        close(instance.firstWriteAt)
        <-instance.release
    }

    return len(payload), nil
}

func TestJsonLogger_TheStampOrderIsTheWriteOrder(t *testing.T) {
    writer := &blockingOrderedWriter{
        firstWriteAt: make(chan struct{}),
        release:      make(chan struct{}),
    }

    logger := NewJsonLogger(writer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})

    firstDone := make(chan struct{})
    go func() {
        defer close(firstDone)

        logger.Info("first", nil)
    }()

    <-writer.firstWriteAt

    secondDone := make(chan struct{})
    go func() {
        defer close(secondDone)

        logger.Info("second", nil)
    }()

    heldOpen := 150 * time.Millisecond
    time.Sleep(heldOpen)

    close(writer.release)

    <-firstDone
    <-secondDone

    writer.mutex.Lock()
    written := writer.written
    writer.mutex.Unlock()

    if 2 != len(written) {
        t.Fatalf("expected both records to be written, got %d", len(written))
    }

    firstStamp := stampOfRecord(t, written[0])
    secondStamp := stampOfRecord(t, written[1])

    if false == secondStamp.After(firstStamp) {
        t.Fatalf("expected the second record to be stamped after the first, got %v and %v", firstStamp, secondStamp)
    }

    if secondStamp.Sub(firstStamp) < heldOpen/2 {
        t.Fatalf(
            "expected the second stamp to be taken after the first write completed, got a gap of %v while the write was held open for %v",
            secondStamp.Sub(firstStamp),
            heldOpen,
        )
    }
}

func stampOfRecord(t *testing.T, payload []byte) time.Time {
    t.Helper()

    entry := map[string]any{}
    if unmarshalErr := json.Unmarshal(bytes.TrimSpace(payload), &entry); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v", unmarshalErr)
    }

    stamp, isString := entry["time"].(string)
    if false == isString {
        t.Fatalf("expected a stamp on the record, got %v", entry["time"])
    }

    parsed, parseErr := time.Parse(time.RFC3339Nano, stamp)
    if nil != parseErr {
        t.Fatalf("unexpected stamp format: %v", parseErr)
    }

    return parsed
}

func TestJsonLogger_EnabledAnswersTheThresholdLogItselfApplies(t *testing.T) {
    logger := NewJsonLogger(io.Discard, JsonLoggerConfig{MinLevel: loggingcontract.LevelWarning})

    cases := []struct {
        level    loggingcontract.Level
        expected bool
    }{
        {loggingcontract.LevelDebug, false},
        {loggingcontract.LevelInfo, false},
        {loggingcontract.LevelWarning, true},
        {loggingcontract.LevelError, true},
        {loggingcontract.LevelEmergency, true},
        {loggingcontract.Level("audit"), true},
    }

    for _, testCase := range cases {
        if testCase.expected != logger.Enabled(testCase.level) {
            t.Fatalf("expected %q enabled=%v under a warning threshold", testCase.level, testCase.expected)
        }
    }
}

func TestJsonLogger_EnabledReportsNothingOnceClosed(t *testing.T) {
    file, createErr := os.CreateTemp(t.TempDir(), "melody-json-logger-enabled-*.log")
    if nil != createErr {
        t.Fatalf("unexpected temp file error: %v", createErr)
    }

    logger := NewJsonLogger(file, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug})

    if false == logger.Enabled(loggingcontract.LevelDebug) {
        t.Fatalf("expected debug to be enabled before the logger is closed")
    }

    if closeErr := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    }).CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if true == logger.Enabled(loggingcontract.LevelEmergency) {
        t.Fatalf("expected a closed logger to report nothing enabled")
    }
}

func TestNewJsonLogger_StampsTheRecordFromTheInjectedClock(t *testing.T) {
    frozenInstant := time.Date(2026, time.August, 26, 10, 30, 0, 123456789, time.UTC)

    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(
        buffer,
        JsonLoggerConfig{
            MinLevel: loggingcontract.LevelInfo,
            Labels:   loggingcontract.DefaultLevelLabels(),
            Clock:    clock.NewFrozenClock(frozenInstant),
        },
    )

    logger.Info("stamped", nil)

    var payload map[string]any
    if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &payload); nil != unmarshalErr {
        t.Fatalf("invalid json: %v", unmarshalErr)
    }

    stamp, ok := payload["time"].(string)
    if false == ok {
        t.Fatalf("missing time")
    }
    if frozenInstant.Format(jsonLogTimestampLayout) != stamp {
        t.Fatalf("expected the frozen instant %s, got %s", frozenInstant.Format(jsonLogTimestampLayout), stamp)
    }
}

func TestNewJsonLogger_StampsAreFixedWidthSoTheirTextOrderIsTheWriteOrder(t *testing.T) {
    instants := []time.Time{
        time.Date(2026, time.August, 26, 10, 30, 0, 0, time.UTC),
        time.Date(2026, time.August, 26, 10, 30, 0, 500000000, time.UTC),
        time.Date(2026, time.August, 26, 13, 30, 0, 750000000, time.FixedZone("east", 3*60*60)),
        time.Date(2026, time.August, 26, 10, 30, 1, 0, time.UTC),
    }

    stamps := []string{}
    for _, instant := range instants {
        buffer := &bytes.Buffer{}
        logger := NewJsonLogger(
            buffer,
            JsonLoggerConfig{
                MinLevel: loggingcontract.LevelInfo,
                Labels:   loggingcontract.DefaultLevelLabels(),
                Clock:    clock.NewFrozenClock(instant),
            },
        )

        logger.Info("stamped", nil)

        var payload map[string]any
        if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &payload); nil != unmarshalErr {
            t.Fatalf("invalid json: %v", unmarshalErr)
        }

        stamp, ok := payload["time"].(string)
        if false == ok {
            t.Fatalf("missing time")
        }

        stamps = append(stamps, stamp)
    }

    sorted := append([]string{}, stamps...)
    sort.Strings(sorted)

    for index := range stamps {
        if stamps[index] != sorted[index] {
            t.Fatalf("the stamps do not sort into the order they were written: written %v, sorted %v", stamps, sorted)
        }
    }
}

func TestNewJsonLogger_ANilClockStampsFromTheProcessClock(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{})

    before := time.Now()
    logger.Info("stamped", nil)
    after := time.Now()

    var payload map[string]any
    if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &payload); nil != unmarshalErr {
        t.Fatalf("invalid json: %v", unmarshalErr)
    }

    stamp, parseErr := time.Parse(jsonLogTimestampLayout, payload["time"].(string))
    if nil != parseErr || stamp.Before(before) || stamp.After(after) {
        t.Fatalf("expected a stamp from the process clock between %v and %v, got %v (%v)", before, after, payload["time"], parseErr)
    }
}

func TestNewJsonLogger_TheZeroConfigWritesInfoWithTheDefaultLabels(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{})

    logger.Debug("dropped", nil)
    logger.Info("written", nil)

    if true == strings.Contains(buffer.String(), "dropped") {
        t.Fatalf("expected an absent min level to drop debug, got %q", buffer.String())
    }

    var payload map[string]any
    if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &payload); nil != unmarshalErr {
        t.Fatalf("expected one info record, got %q (%v)", buffer.String(), unmarshalErr)
    }

    expectedLabel, _ := json.Marshal(loggingcontract.DefaultLevelLabels().LabelFor(loggingcontract.LevelInfo))
    if renderedLabel, _ := json.Marshal(payload["level"]); string(expectedLabel) != string(renderedLabel) {
        t.Fatalf("expected the default info label %s, got %s", expectedLabel, renderedLabel)
    }
}

func TestNewJsonLogger_RefusesAFieldOutsideItsRuleByName(t *testing.T) {
    var typedNilClock *clock.FrozenClock

    cases := map[string]struct {
        config  JsonLoggerConfig
        message string
        field   string
    }{
        "typed nil clock":                       {JsonLoggerConfig{Clock: typedNilClock}, "json logger clock is a typed nil", "JsonLoggerConfig.Clock"},
        "cause chain depth zero":                {JsonLoggerConfig{CauseChainDepth: bound.Of(0)}, "the limit is below its minimum", "JsonLoggerConfig.CauseChainDepth"},
        "cause chain depth unlimited":           {JsonLoggerConfig{CauseChainDepth: bound.UnlimitedCount()}, "the limit does not admit unlimited", "JsonLoggerConfig.CauseChainDepth"},
        "normalization depth zero":              {JsonLoggerConfig{ContextNormalizationDepth: bound.Of(0)}, "the limit is below its minimum", "JsonLoggerConfig.ContextNormalizationDepth"},
        "normalization depth above the ceiling": {JsonLoggerConfig{ContextNormalizationDepth: bound.Of(normalizeJsonContextMaxDepth + 1)}, "the limit is above its maximum", "JsonLoggerConfig.ContextNormalizationDepth"},
        "normalization depth unlimited":         {JsonLoggerConfig{ContextNormalizationDepth: bound.UnlimitedCount()}, "the limit does not admit unlimited", "JsonLoggerConfig.ContextNormalizationDepth"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewJsonLogger(&bytes.Buffer{}, testCase.config)
            }, testCase.message)

            context := recoveredPanicContext(func() {
                NewJsonLogger(&bytes.Buffer{}, testCase.config)
            })
            if testCase.field != context["field"] {
                t.Fatalf("expected the refusal to name %s, got %v", testCase.field, context)
            }
        })
    }
}

func TestNewJsonLogger_AConfiguredNormalizationDepthCutsTheContextThere(t *testing.T) {
    nested := map[string]any{"leaf": "reached"}
    for level := 0; level < 4; level++ {
        nested = map[string]any{"level": nested}
    }

    defaultBuffer := &bytes.Buffer{}
    NewJsonLogger(defaultBuffer, JsonLoggerConfig{}).Info("message", loggingcontract.Context{"root": nested})
    if false == strings.Contains(defaultBuffer.String(), `"leaf":"reached"`) {
        t.Fatalf("expected the default depth to walk the whole context, got %q", defaultBuffer.String())
    }

    cutBuffer := &bytes.Buffer{}
    NewJsonLogger(cutBuffer, JsonLoggerConfig{ContextNormalizationDepth: bound.Of(3)}).Info("message", loggingcontract.Context{"root": nested})
    if true == strings.Contains(cutBuffer.String(), `"leaf":"reached"`) || false == strings.Contains(cutBuffer.String(), testEncodedJsonString(t, normalizeJsonContextDepthMarker)) {
        t.Fatalf("expected a depth of 3 to replace the deeper levels with the depth marker, got %q", cutBuffer.String())
    }
}

func testLinkedCause(links int) error {
    var causeErr error
    for index := links; 0 < index; index-- {
        causeErr = exception.NewError(fmt.Sprintf("link %d", index), exceptioncontract.Context{"link": index}, causeErr)
    }

    return causeErr
}

func testChainLengthOf(t *testing.T, buffer *bytes.Buffer) int {
    t.Helper()

    var payload map[string]any
    if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &payload); nil != unmarshalErr {
        t.Fatalf("invalid json %q: %v", buffer.String(), unmarshalErr)
    }

    recordContext, _ := payload["context"].(map[string]any)
    chain, _ := recordContext["causeChain"].([]any)
    contextChain, _ := recordContext["causeContextChain"].([]any)
    if len(chain) != len(contextChain) {
        t.Fatalf("expected the context chain cut with the message chain, got %d and %d", len(chain), len(contextChain))
    }

    return len(chain)
}

func TestLogError_WritesTheCauseChainAtTheLoggersConfiguredDepth(t *testing.T) {
    for formName, topOf := range map[string]func(error) error{
        "an *exception.Error": func(causeErr error) error {
            return exception.NewError("top", nil, causeErr)
        },
        "a plain error": func(causeErr error) error {
            return fmt.Errorf("top: %w", causeErr)
        },
    } {
        causeErr := testLinkedCause(3)

        defaultBuffer := &bytes.Buffer{}
        LogError(NewJsonLogger(defaultBuffer, JsonLoggerConfig{}), topOf(causeErr))
        if 3 != testChainLengthOf(t, defaultBuffer) {
            t.Fatalf("%s: expected the default depth to write the three links, got %d", formName, testChainLengthOf(t, defaultBuffer))
        }

        defaultBuffer.Reset()
        LogError(NewJsonLogger(defaultBuffer, JsonLoggerConfig{}), topOf(testLinkedCause(12)))
        if 8 != testChainLengthOf(t, defaultBuffer) {
            t.Fatalf("%s: expected the default depth to cut a twelve-link chain at eight, got %d", formName, testChainLengthOf(t, defaultBuffer))
        }

        shallowBuffer := &bytes.Buffer{}
        shallowLogger := NewJsonLogger(shallowBuffer, JsonLoggerConfig{CauseChainDepth: bound.Of(2)})
        LogError(shallowLogger, topOf(causeErr))
        if 2 != testChainLengthOf(t, shallowBuffer) {
            t.Fatalf("%s: expected a depth of 2 to write two links, got %d", formName, testChainLengthOf(t, shallowBuffer))
        }

        for name, decorated := range map[string]loggingcontract.Logger{
            "request": NewRequestLogger(shallowLogger, "request-id", "requestId"),
            "process": NewProcessLogger(shallowLogger, "process-id", "processId"),
        } {
            shallowBuffer.Reset()
            LogError(decorated, topOf(causeErr))
            if 2 != testChainLengthOf(t, shallowBuffer) {
                t.Fatalf("%s: expected the %s logger to forward its base's depth of 2, got %d", formName, name, testChainLengthOf(t, shallowBuffer))
            }
        }

        defaultLoggerRecord := captureStandardLog(func() {
            LogError(NewDefaultLogger(DefaultLoggerConfig{CauseChainDepth: bound.Of(2)}), topOf(causeErr))
        })
        if false == strings.Contains(defaultLoggerRecord, "link 2") || true == strings.Contains(defaultLoggerRecord, "link 3") {
            t.Fatalf("%s: expected the default logger's depth of 2 to cut the chain after the second link, got %q", formName, defaultLoggerRecord)
        }

        deepBuffer := &bytes.Buffer{}
        LogError(NewJsonLogger(deepBuffer, JsonLoggerConfig{CauseChainDepth: bound.Of(10)}), topOf(testLinkedCause(12)))
        if 10 != testChainLengthOf(t, deepBuffer) {
            t.Fatalf("%s: expected a depth of 10 to write ten links past the default eight, got %d", formName, testChainLengthOf(t, deepBuffer))
        }
    }

    if causeChainDefaultDepth != loggerCauseChainDepth(nil) || causeChainDefaultDepth != loggerCauseChainDepth(NewNopLogger()) {
        t.Fatalf("expected a nil logger and the no-op logger to take the default")
    }
}

func TestLogError_AForeignNonPositiveDepth_WritesOneLinkOfAPlainErrorsChain(t *testing.T) {
    for _, reportedDepth := range []int{0, -3} {
        logger := &depthReportingLogger{depth: reportedDepth}

        LogError(logger, fmt.Errorf("top: %w", testLinkedCause(3)))

        causeChain, _ := logger.lastContext["causeChain"].([]string)
        if 1 != len(causeChain) || "link 1" != causeChain[0] {
            t.Fatalf("depth %d: expected one link, got %v", reportedDepth, logger.lastContext["causeChain"])
        }
    }
}

type depthReportingLogger struct {
    captureLogger
    depth int
}

func (instance *depthReportingLogger) CauseChainDepth() int {
    return instance.depth
}

func TestJsonLogger_AContextValueThatLogsWhileItRendersDoesNotDeadlockTheLogger(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    done := make(chan struct{})

    go func() {
        defer close(done)

        logger.Info("outer", loggingcontract.Context{"value": &loggingReentrantValue{logger: logger}})
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatalf("the logger deadlocked on a context value that logs while it renders")
    }

    if false == strings.Contains(buffer.String(), "from inside the marshaller") {
        t.Fatalf("expected the re-entrant record, got %q", buffer.String())
    }

    if false == strings.Contains(buffer.String(), "outer") {
        t.Fatalf("expected the outer record, got %q", buffer.String())
    }
}

type loggingReentrantValue struct {
    logger loggingcontract.Logger
}

func (instance *loggingReentrantValue) MarshalJSON() ([]byte, error) {
    instance.logger.Info("from inside the marshaller", nil)

    return []byte(`"rendered"`), nil
}

func TestJsonLogger_AStalledStderrEchoDoesNotHoldTheWriteLock(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd

    filled := make(chan struct{})
    echoed := make(chan struct{})

    defer func() {
        _ = readEnd.Close()

        <-filled
        <-echoed

        os.Stderr = originalStderr
        _ = writeEnd.Close()
    }()

    go func() {
        defer close(filled)

        _, _ = writeEnd.Write(make([]byte, 1<<20))
    }()

    time.Sleep(50 * time.Millisecond)

    logger := NewJsonLogger(&refusingWriter{}, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    go func() {
        defer close(echoed)

        logger.Info("the record whose write fails", nil)
    }()

    time.Sleep(50 * time.Millisecond)

    closer, isCloser := logger.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if false == isCloser {
        t.Fatalf("expected the json logger to be closeable")
    }

    closed := make(chan struct{})
    go func() {
        defer close(closed)

        _ = closer.CloseWithContext(context.Background())
    }()

    select {
    case <-closed:
    case <-time.After(5 * time.Second):
        t.Fatalf("Close waited on the write lock while the stderr echo was stalled")
    }
}

type refusingWriter struct {
}

func (instance *refusingWriter) Write(payload []byte) (int, error) {
    return 0, errors.New("the journal destination refuses every record")
}

func TestJsonLogger_SpellsTheInvisibleRunesAsJsonEscapes(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Info("path /a\u202etxt.exe", map[string]any{"header": "x\u2066y\u200bz"})

    line := buffer.Bytes()

    for _, invisible := range []string{"\u202e", "\u2066", "\u200b"} {
        if true == bytes.Contains(line, []byte(invisible)) {
            t.Fatalf("a raw invisible rune %U survived in %q", []rune(invisible)[0], line)
        }
    }

    var payload map[string]any
    if decodeErr := json.Unmarshal(line, &payload); nil != decodeErr {
        t.Fatalf("invalid json: %v for %q", decodeErr, line)
    }

    context, isMap := payload["context"].(map[string]any)
    if "path /a\u202etxt.exe" != payload["message"] || false == isMap || "x\u2066y\u200bz" != context["header"] {
        t.Fatalf("expected the record decoded to the values given, got %#v", payload)
    }
}

func TestJsonLogger_SpellsTheC1BlockAsJsonEscapes(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Info("hi\xc2\x9bthere", map[string]any{"k": "v\xc2\x85w"})

    line := buffer.Bytes()

    for _, continuation := range []byte{0x85, 0x9b} {
        if true == bytes.Contains(line, []byte{0xc2, continuation}) {
            t.Fatalf("a raw C1 rune c2 %02x survived in %q", continuation, line)
        }

        spelling := "\\" + "u00" + fmt.Sprintf("%02x", continuation)
        if false == bytes.Contains(line, []byte(spelling)) {
            t.Fatalf("expected the spelling %s in %q", spelling, line)
        }
    }

    var payload map[string]any
    if decodeErr := json.Unmarshal(line, &payload); nil != decodeErr {
        t.Fatalf("invalid json: %v for %q", decodeErr, line)
    }

    if "hi\xc2\x9bthere" != payload["message"] {
        t.Fatalf("expected the message decoded to the value given, got %#v", payload["message"])
    }

    context, isMap := payload["context"].(map[string]any)
    if false == isMap || "v\xc2\x85w" != context["k"] {
        t.Fatalf("expected the context decoded to the value given, got %#v", payload["context"])
    }
}

type panickingJsonMarshaler struct{}

func (instance panickingJsonMarshaler) MarshalJSON() ([]byte, error) {
    panic("the value's encoding dereferences a nil field")
}

func TestJsonLogger_ContainsAContextErrorWhoseErrorPanics(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error("the worker recovered a panic", map[string]any{"panic": &panickingMessageError{}, "worker": "audit"})

    record := buffer.String()
    if false == strings.Contains(record, "error message panicked") || false == strings.Contains(record, `"worker":"audit"`) {
        t.Fatalf("expected the record written with the panicking message named and the rest kept, got %q", record)
    }
}

func TestJsonLogger_ContainsAContextValueWhoseEncodingPanics(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    logger.Error("the worker recovered a panic", map[string]any{"value": panickingJsonMarshaler{}, "worker": "audit"})

    fallbackContext := fallbackContextOf(t, buffer.String())
    if "audit" != fallbackContext["worker"] || false == strings.HasPrefix(fmt.Sprint(fallbackContext["value"]), "<unencodable: encoding the context panicked: the value's encoding dereferences a nil field") {
        t.Fatalf("expected the worker kept and the panicking value named in the fallback, got %v", fallbackContext)
    }
}

func fallbackContextOf(t *testing.T, line string) map[string]any {
    t.Helper()

    data := decodeJsonLine(t, strings.TrimSpace(line))
    if nil == data["marshalError"] {
        t.Fatalf("expected a fallback record, got %s", line)
    }

    contextText, isString := data["context"].(string)
    if false == isString {
        t.Fatalf("expected the fallback context as text, got %T", data["context"])
    }

    fallbackContext := map[string]any{}
    if decodeErr := json.Unmarshal([]byte(contextText), &fallbackContext); nil != decodeErr {
        t.Fatalf("expected the fallback context to spell one object, got %q: %v", contextText, decodeErr)
    }

    return fallbackContext
}

type cyclicThroughAField struct {
    Held map[string]any
}

func TestJsonLogger_FallbackSurvivesACycleHeldThroughAStructField(t *testing.T) {
    logger, buffer := testNewJsonLogger()

    held := map[string]any{}
    held["self"] = cyclicThroughAField{Held: held}

    logger.Error("record", map[string]any{"cycle": held, "service": "the-culprit"})

    fallbackContext := fallbackContextOf(t, buffer.String())
    if "the-culprit" != fallbackContext["service"] || false == strings.HasPrefix(fmt.Sprint(fallbackContext["cycle"]), "<unencodable: ") {
        t.Fatalf("expected the service kept and the cycle named in the fallback, got %v", fallbackContext)
    }
}

type selfPanickingError struct{}

func (instance selfPanickingError) Error() string {
    panic(instance)
}

type selfPanickingJsonMarshaler struct{}

func (instance selfPanickingJsonMarshaler) MarshalJSON() ([]byte, error) {
    panic(selfPanickingError{})
}

func TestJsonLogger_NamesAPanicWhoseNamingPanicsByItsType(t *testing.T) {
    for _, context := range []map[string]any{
        {"panic": selfPanickingError{}, "worker": "audit"},
        {"value": selfPanickingJsonMarshaler{}, "worker": "audit"},
    } {
        logger, buffer := testNewJsonLogger()

        written := func() (escaped any) {
            defer func() {
                escaped = recover()
            }()

            logger.Error("the worker recovered a panic", context)

            return nil
        }()

        record := buffer.String()
        if nil != written || false == strings.Contains(record, "selfPanickingError whose rendering panicked") || false == strings.Contains(record, "audit") {
            t.Fatalf("expected the record written with the panic named by its type, escaped %v, got %q", written, record)
        }
    }
}

func TestJsonLogger_ContainsAContextErrorWhoseErrorPanicsAtTheDepthFloor(t *testing.T) {
    nested := any(map[string]any{"cause": &panickingMessageError{}})
    for level := 0; level < normalizeJsonContextDefaultDepth-1; level++ {
        nested = map[string]any{"level": nested}
    }

    logger, buffer := testNewJsonLogger()
    logger.Error("message", loggingcontract.Context{"root": nested})

    if false == strings.Contains(buffer.String(), `"cause":"error message panicked`) {
        t.Fatalf("expected the error at the floor rendered as panicked, got a record of %d bytes", buffer.Len())
    }
}

type maskingContextMap map[string]any

func (instance maskingContextMap) MarshalJSON() ([]byte, error) {
    return []byte(`{"masked":true}`), nil
}

type labelContextSlice []any

func (instance labelContextSlice) MarshalText() ([]byte, error) {
    return []byte("labels"), nil
}

func TestJsonLogger_ADefinedMapTypeRendersThroughItsOwnMarshaler(t *testing.T) {
    buffer := &bytes.Buffer{}
    NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug}).Info("probe", map[string]any{"k": maskingContextMap{"secret": "x"}})

    if false == strings.Contains(buffer.String(), `"k":{"masked":true}`) || true == strings.Contains(buffer.String(), "secret") {
        t.Fatalf("expected the map rendered through its own MarshalJSON, got %s", buffer.String())
    }
}

func TestJsonLogger_ADefinedSliceTypeRendersThroughItsOwnTextMarshaler(t *testing.T) {
    buffer := &bytes.Buffer{}
    NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelDebug}).Info("probe", map[string]any{"k": labelContextSlice{"a", "b"}})

    if false == strings.Contains(buffer.String(), `"k":"labels"`) {
        t.Fatalf("expected the slice rendered through its own MarshalText, got %s", buffer.String())
    }
}

func TestNormalizeJsonValue_AMarshalerAtTheDepthFloorPassesAsItIs(t *testing.T) {
    normalized := normalizeJsonValue(maskingContextMap{"secret": "x"}, 0, map[jsonContextVisitKey]struct{}{})

    if _, kept := normalized.(maskingContextMap); false == kept {
        t.Fatalf("expected the marshaler handed on at the floor, got %#v", normalized)
    }
}

func BenchmarkJsonLogger_Log(b *testing.B) {
    caseList := []struct {
        name    string
        context loggingcontract.Context
    }{
        {
            name:    "empty",
            context: nil,
        },
        {
            name: "scalar",
            context: loggingcontract.Context{
                "service": "service.catalog",
                "attempt": 3,
                "enabled": true,
                "elapsed": 1.5,
            },
        },
        {
            name: "nested",
            context: loggingcontract.Context{
                "service": "service.catalog",
                "cause":   errors.New("connection refused"),
                "chain": []any{
                    map[string]any{"message": "first", "context": map[string]any{"host": "db", "port": 3306}},
                    map[string]any{"message": "second", "context": map[string]any{"host": "cache", "port": 6379}},
                },
            },
        },
        {
            name: "marshaler",
            context: loggingcontract.Context{
                "payload": maskingContextMap{"secret": "value"},
            },
        },
    }

    for _, benchmarkCase := range caseList {
        b.Run(benchmarkCase.name, func(b *testing.B) {
            logger := NewJsonLogger(io.Discard, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

            b.ReportAllocs()
            b.ResetTimer()

            for index := 0; index < b.N; index++ {
                logger.Info("record", benchmarkCase.context)
            }
        })
    }
}

type panicOnceWriter struct {
    mutex    sync.Mutex
    panicked bool
    written  bytes.Buffer
}

func (instance *panicOnceWriter) Write(payload []byte) (int, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if false == instance.panicked {
        instance.panicked = true
        panic("the writer failed mid-record")
    }

    return instance.written.Write(payload)
}

func TestJsonLogger_AWriterThatPanicsLeavesTheLockFreeForTheNextRecord(t *testing.T) {
    writer := &panicOnceWriter{}
    logger := NewJsonLogger(writer, JsonLoggerConfig{MinLevel: loggingcontract.LevelInfo})

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected the writer's panic to reach the caller")
            }
        }()

        logger.Info("first", nil)
    }()

    written := make(chan struct{})
    go func() {
        logger.Info("second", nil)
        close(written)
    }()

    select {
    case <-written:
    case <-time.After(time.Second):
        t.Fatalf("expected the second record written, the lock was kept by the panicking write")
    }

    writer.mutex.Lock()
    defer writer.mutex.Unlock()

    if false == strings.Contains(writer.written.String(), `"message":"second"`) {
        t.Fatalf("expected the second record, got %q", writer.written.String())
    }
}

type contextClosingWriter struct {
    closedWith  context.Context
    plainCloses int
}

func (instance *contextClosingWriter) Write(data []byte) (int, error) {
    return len(data), nil
}

func (instance *contextClosingWriter) Close() error {
    instance.plainCloses++

    return nil
}

func (instance *contextClosingWriter) CloseWithContext(closeContext context.Context) error {
    instance.closedWith = closeContext

    return nil
}

type contextOnlyClosingWriter struct {
    closedWith context.Context
}

func (instance *contextOnlyClosingWriter) Write(data []byte) (int, error) {
    return len(data), nil
}

func (instance *contextOnlyClosingWriter) CloseWithContext(closeContext context.Context) error {
    instance.closedWith = closeContext

    return nil
}

func TestJsonLogger_ClosesAContextCloserThroughItsContextDoor(t *testing.T) {
    writer := &contextOnlyClosingWriter{}
    logger := newJsonLogger(writer, JsonLoggerConfig{})

    closeContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    if closeErr := logger.CloseWithContext(closeContext); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if closeContext != writer.closedWith || false == logger.Closed() {
        t.Fatalf("expected a writer with the context door alone closed through it, got %v", writer.closedWith)
    }
}

func TestJsonLogger_CloseHandsTheContextToAWriterThatTakesOne(t *testing.T) {
    writer := &contextClosingWriter{}
    closeContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    if closeErr := newJsonLogger(writer, JsonLoggerConfig{}).CloseWithContext(closeContext); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if closeContext != writer.closedWith || 0 != writer.plainCloses {
        t.Fatalf("expected the writer closed under the teardown's context alone, got context %v and %d plain closes", writer.closedWith, writer.plainCloses)
    }
}

type stalledCloseWriter struct {
    entered chan struct{}
    release chan struct{}
    closed  atomic.Bool
}

func (instance *stalledCloseWriter) Write(data []byte) (int, error) {
    close(instance.entered)
    <-instance.release

    return len(data), nil
}

func (instance *stalledCloseWriter) Close() error {
    instance.closed.Store(true)

    return nil
}

func TestJsonLogger_CloseWithContextIsBoundedByItsContextWhileAWriteIsStalled(t *testing.T) {
    writer := &stalledCloseWriter{entered: make(chan struct{}), release: make(chan struct{})}
    logger := newJsonLogger(writer, JsonLoggerConfig{})

    go logger.Info("stalled", nil)
    <-writer.entered

    closeContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    startedAt := time.Now()
    closeErr := logger.CloseWithContext(closeContext)
    elapsed := time.Since(startedAt)
    close(writer.release)

    if false == errors.Is(closeErr, ErrJsonLoggerCloseWaitExpired) || false == errors.Is(closeErr, context.DeadlineExceeded) {
        t.Fatalf("expected the close refused over the stalled write, got %v", closeErr)
    }

    if 2*time.Second < elapsed || true == writer.closed.Load() || true == logger.Closed() {
        t.Fatalf("expected the close bounded and the writer left open, took %v closed %v", elapsed, writer.closed.Load())
    }

    if closeErr := logger.CloseWithContext(context.Background()); nil != closeErr || false == writer.closed.Load() {
        t.Fatalf("expected a later close to close the writer, got %v", closeErr)
    }
}

type jsonLoggerProbeDsn string

func TestJsonLogger_RedactsADefinedStringTypeAndTheStringsOfAMapOrSliceOfAnotherShape(t *testing.T) {
    for name, value := range map[string]any{
        "a defined string type":            jsonLoggerProbeDsn("postgres://app:s3cret@db/app"),
        "a map of strings":                 map[string]string{"dsn": "postgres://app:s3cret@db/app"},
        "a slice of a defined string type": []jsonLoggerProbeDsn{"postgres://app:s3cret@db/app"},
        "a map of slices of strings":       map[string][]string{"dsn": {"postgres://app:s3cret@db/app"}},
    } {
        var buffer bytes.Buffer
        NewJsonLogger(&buffer, JsonLoggerConfig{}).Info("connect", loggingcontract.Context{"value": value})

        if true == strings.Contains(buffer.String(), "s3cret") || false == strings.Contains(buffer.String(), "xxxxx@db") {
            t.Fatalf("%s: expected the record redacted, got %s", name, buffer.String())
        }
    }
}

type jsonLoggerProbeConfig struct {
    Dsn      string
    Fallback *string
    Nested   *jsonLoggerProbeConfig `json:"nested,omitempty"`
    Port     int64
}

type jsonLoggerProbeKey struct {
    name string
}

func (instance jsonLoggerProbeKey) MarshalText() ([]byte, error) {
    return []byte(instance.name), nil
}

func TestJsonLogger_RedactsTheStringsOfAStructAPointerAndAMapOfAnotherKey(t *testing.T) {
    fallback := "mysql://app:s3cret@db/app"

    for name, value := range map[string]any{
        "a struct field":            jsonLoggerProbeConfig{Dsn: "postgres://app:s3cret@db/app", Port: 9007199254740993},
        "a pointer to a string":     &fallback,
        "a pointer to a struct":     &jsonLoggerProbeConfig{Fallback: &fallback, Port: 9007199254740993},
        "a nested struct":           jsonLoggerProbeConfig{Nested: &jsonLoggerProbeConfig{Dsn: "postgres://app:s3cret@db/app"}, Port: 9007199254740993},
        "a map of an integer key":   map[int64]string{9007199254740993: "postgres://app:s3cret@db/app"},
        "a map of a marshaling key": map[jsonLoggerProbeKey]any{{name: "dsn"}: jsonLoggerProbeConfig{Dsn: "postgres://app:s3cret@db/app", Port: 9007199254740993}},
    } {
        var buffer bytes.Buffer
        NewJsonLogger(&buffer, JsonLoggerConfig{}).Info("connect", loggingcontract.Context{"value": value})

        if true == strings.Contains(buffer.String(), "s3cret") || false == strings.Contains(buffer.String(), "xxxxx@db") {
            t.Fatalf("%s: expected the record redacted, got %s", name, buffer.String())
        }

        if "a pointer to a string" != name && false == strings.Contains(buffer.String(), "9007199254740993") {
            t.Fatalf("%s: expected the number written exactly as the encoder writes it, got %s", name, buffer.String())
        }
    }
}

func TestJsonLogger_AStructAtTheDepthFloorIsTheMarkerAndAPointerToATextIsRedacted(t *testing.T) {
    fallback := "mysql://app:s3cret@db/app"

    var buffer bytes.Buffer
    NewJsonLogger(&buffer, JsonLoggerConfig{ContextNormalizationDepth: bound.Of(1)}).Info("connect", loggingcontract.Context{
        "outer": map[string]any{
            "config":   jsonLoggerProbeConfig{Dsn: "postgres://app:s3cret@db/app"},
            "fallback": &fallback,
        },
    })

    if true == strings.Contains(buffer.String(), "s3cret") || false == strings.Contains(buffer.String(), `"config":"\u003cdepth limit\u003e"`) || false == strings.Contains(buffer.String(), "xxxxx@db") {
        t.Fatalf("expected the struct at the floor written as the marker and the text redacted, got %s", buffer.String())
    }
}
