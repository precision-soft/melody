package logging

import (
    "bytes"
    "context"
    "encoding"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "os"
    "reflect"
    "sort"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/textvalue"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* jsonLogTimestampLayout is RFC 3339 with the nanosecond field at full width, so the stamps sort as text; time.RFC3339Nano trims trailing zeros. */
const jsonLogTimestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

/* JsonLoggerConfig configures a json logger; the zero value is the framework's. */
type JsonLoggerConfig struct {
    /* MinLevel is the lowest level written; info when left out, an unknown level refused. */
    MinLevel loggingcontract.Level

    /* Labels names the levels in the record; a level it leaves out, every level when nil, is named as the default labels name it. */
    Labels loggingcontract.LevelLabels

    /* Clock stamps the records; the process clock when nil, a typed nil refused. */
    Clock clockcontract.Clock

    /* CauseChainDepth is how many links of an error's cause chain LogError writes; 8 when left out, at least 1, unlimited refused since a chain can be cyclic. */
    CauseChainDepth bound.Count

    /* ContextNormalizationDepth is how deep a record's context is walked before the rest is written as a depth marker; 9990 when left out, below the 10000 levels past which the encoder of Go 1.27 refuses the whole context, from 1 to 10000, unlimited refused since a deeper walk can overflow the goroutine stack. */
    ContextNormalizationDepth bound.Count
}

var jsonLoggerCauseChainDepthRule = causeChainDepthRule("JsonLoggerConfig.CauseChainDepth")

var jsonLoggerContextNormalizationDepthRule = bound.Rule[int]{
    Name:    "JsonLoggerConfig.ContextNormalizationDepth",
    Default: normalizeJsonContextDefaultDepth,
    Minimum: 1,
    Maximum: normalizeJsonContextMaxDepth,
}

/* ErrJsonLoggerCloseWaitExpired is the refusal CloseWithContext answers when its context ends while a write still holds the journal; the writer is left open. */
var ErrJsonLoggerCloseWaitExpired = errors.New("the json logger close ran out of its context while a write held the journal")

/* NewJsonLogger writes one json record per line to output, which is required, refusing a config field outside its rule by name. */
func NewJsonLogger(output io.Writer, config JsonLoggerConfig) loggingcontract.Logger {
    return newJsonLogger(output, config)
}

func newJsonLogger(output io.Writer, config JsonLoggerConfig) *jsonLogger {
    if true == exception.IsNil(output) {
        exception.Panic(
            exception.NewError("json logger output is not provided", nil, nil),
        )
    }

    minLevel := config.MinLevel
    if "" == minLevel {
        minLevel = loggingcontract.LevelInfo
    }

    if nil != config.Clock && true == exception.IsNil(config.Clock) {
        exception.Panic(
            exception.NewError(
                "json logger clock is a typed nil",
                exceptioncontract.Context{
                    "field": "JsonLoggerConfig.Clock",
                },
                nil,
            ),
        )
    }

    causeChainDepth, causeChainDepthErr := bound.Resolve(config.CauseChainDepth, jsonLoggerCauseChainDepthRule)
    if nil != causeChainDepthErr {
        exception.Panic(exception.FromError(causeChainDepthErr))
    }

    contextNormalizationDepth, contextNormalizationDepthErr := bound.Resolve(config.ContextNormalizationDepth, jsonLoggerContextNormalizationDepthRule)
    if nil != contextNormalizationDepthErr {
        exception.Panic(exception.FromError(contextNormalizationDepthErr))
    }

    if false == IsValidLevel(minLevel) {
        exception.Panic(
            exception.NewError(
                "invalid json logger min level",
                map[string]any{
                    "level": string(minLevel),
                },
                nil,
            ),
        )
    }

    /* the labels are copied: the map is read lock-free on every Log call, so a caller mutating the map it still holds would be a fatal concurrent map access */
    copiedLabels := copyLevelLabels(config.Labels)

    return &jsonLogger{
        writeSlot:          make(chan struct{}, 1),
        output:             output,
        minLevel:           minLevel,
        levelLabels:        copiedLabels,
        encodedLevelLabels: encodeLevelLabels(copiedLabels),
        clock:              config.Clock,

        causeChainDepth:           causeChainDepth.Value,
        contextNormalizationDepth: contextNormalizationDepth.Value,
    }
}

func encodeLevelLabels(labels loggingcontract.LevelLabels) map[loggingcontract.Level][]byte {
    encoded := make(map[loggingcontract.Level][]byte, len(labels))
    for level := range labels {
        encoded[level] = encodeLevelLabel(labels.LabelFor(level))
    }

    return encoded
}

/* encodeLevelLabel cannot fail: LabelFor answers a label holding an int or a string, and the label's MarshalJSON encodes that value alone */
func encodeLevelLabel(label loggingcontract.LevelLabel) []byte {
    encoded, _ := json.Marshal(label)

    return encoded
}

func (instance *jsonLogger) encodedLevelLabel(level loggingcontract.Level, label loggingcontract.LevelLabel) []byte {
    if encoded, exists := instance.encodedLevelLabels[level]; true == exists {
        return encoded
    }

    return encodeLevelLabel(label)
}

type jsonLogger struct {
    /* a one-slot channel is the write lock, so CloseWithContext can wait for it under its context */
    writeSlot   chan struct{}
    output      io.Writer
    minLevel    loggingcontract.Level
    levelLabels loggingcontract.LevelLabels
    /* read lock-free like levelLabels, and never written after construction */
    encodedLevelLabels map[loggingcontract.Level][]byte
    /* nil means the process clock, for the emergency and exit-path loggers that cannot be handed one */
    clock                     clockcontract.Clock
    causeChainDepth           int
    contextNormalizationDepth int
    /* closed is atomic so Closed answers without the write lock, which a Write into a stalled pipe could hold while the exit handler asks; the flag is still written holding writeSlot */
    closed           atomic.Bool
    writeFailureOnce sync.Once
}

/* effectivePriorityForLevel weighs a level outside the five known ones as error, so an empty or unknown level is never dropped as debug; the label keeps the raw level. */
func effectivePriorityForLevel(level loggingcontract.Level) int {
    if false == IsValidLevel(level) {
        return priorityForLevel(loggingcontract.LevelError)
    }

    return priorityForLevel(level)
}

func (instance *jsonLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    if effectivePriorityForLevel(level) < priorityForLevel(instance.minLevel) {
        return
    }

    label := instance.levelLabels.LabelFor(level)

    /* the caller's marshallers may log through this logger, so they run outside the lock */
    normalizedContext := normalizeJsonContext(context, instance.contextNormalizationDepth)
    encodedContext, contextMarshalErr := marshalJsonContextContained(normalizedContext)

    renderedContext := ""
    encodedMessage := []byte(nil)
    encodedLabel := []byte(nil)
    if nil != contextMarshalErr {
        renderedContext = renderJsonContextByKey(normalizedContext)
    } else {
        encodedMessage, _ = json.Marshal(internal.RedactUrlUserInfoInText(message))
        encodedLabel = instance.encodedLevelLabel(level, label)
    }

    /* stamped under the lock in UTC at fixed width, so text order is write order */
    writeErr := func() (writeErr error) {
        instance.writeSlot <- struct{}{}
        /* deferred, so a writer that panics leaves the lock free for every later record and for CloseWithContext */
        defer func() {
            <-instance.writeSlot
        }()

        if true == instance.closed.Load() {
            return nil
        }

        instant := instance.currentInstant().UTC()

        encoded := []byte(nil)
        if nil == contextMarshalErr {
            /* the envelope is assembled from already-encoded parts: a json.RawMessage handed back to the encoder is re-validated one level deeper, so a context at the depth bound would be refused once wrapped */
            encoded = make([]byte, 0, len(encodedMessage)+len(encodedLabel)+len(jsonLogTimestampLayout)+len(encodedContext)+48)
            encoded = append(encoded, `{"message":`...)
            encoded = append(encoded, encodedMessage...)
            encoded = append(encoded, `,"level":`...)
            encoded = append(encoded, encodedLabel...)
            encoded = append(encoded, `,"time":"`...)
            encoded = instant.AppendFormat(encoded, jsonLogTimestampLayout)
            encoded = append(encoded, `","context":`...)
            encoded = append(encoded, encodedContext...)
            encoded = append(encoded, '}')
        } else {
            /* one unmarshalable value must not cost the other keys of a failure record */
            fallback := map[string]any{
                "message":      internal.RedactUrlUserInfoInText(message),
                "level":        label,
                "time":         instant.Format(jsonLogTimestampLayout),
                "marshalError": contextMarshalErr.Error(),
                "context":      renderedContext,
            }

            encoded, _ = json.Marshal(fallback)
        }

        if 0 < len(encoded) {
            /* the encoder leaves the C1 block and the bidi and zero-width runes raw, so they are escaped before the write: a reader splitting on Unicode line boundaries or a terminal tailing the file then sees no control sequence and no reordered value */
            _, writeErr = instance.output.Write(append(internal.EscapeJsonDiagnosticText(encoded), '\n'))
        }

        return writeErr
    }()

    /* the echo is written after the lock is released: a stderr pipe nobody drains blocks, which under the lock would park every goroutine that logs, and CloseWithContext with them */
    if nil != writeErr {
        instance.reportWriteFailure(writeErr)
    }
}

func (instance *jsonLogger) currentInstant() time.Time {
    if nil == instance.clock {
        return time.Now()
    }

    return instance.clock.Now()
}

/* writes to stderr directly, since EmergencyLogger would re-enter the failed Write */
func (instance *jsonLogger) reportWriteFailure(writeErr error) {
    if os.Stderr == instance.output {
        return
    }

    instance.writeFailureOnce.Do(func() {
        fmt.Fprintf(os.Stderr, "melody: the json logger failed to write a record to its output: %v\n", writeErr)
    })
}

func (instance *jsonLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *jsonLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *jsonLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *jsonLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *jsonLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

/* CloseWithContext waits for a stalled write at most as long as the context, answering ErrJsonLoggerCloseWaitExpired; os.Stdout and os.Stderr are left open. */
func (instance *jsonLogger) CloseWithContext(closeContext context.Context) error {
    if true == exception.IsNil(closeContext) {
        closeContext = context.Background()
    }

    select {
    case instance.writeSlot <- struct{}{}:

    default:
        select {
        case instance.writeSlot <- struct{}{}:

        case <-closeContext.Done():
            return exception.NewError(ErrJsonLoggerCloseWaitExpired.Error(), nil, errors.Join(ErrJsonLoggerCloseWaitExpired, closeContext.Err()))
        }
    }
    defer func() {
        <-instance.writeSlot
    }()

    if true == instance.closed.Load() {
        return nil
    }

    if os.Stdout == instance.output || os.Stderr == instance.output {
        return nil
    }

    /* a writer that bounds its own close, the reopenable file writer joining its watcher, is closed under the teardown's deadline */
    if contextCloser, isContextCloser := instance.output.(interface {
        CloseWithContext(closeContext context.Context) error
    }); true == isContextCloser && false == exception.IsNil(contextCloser) {
        instance.closed.Store(true)

        return contextCloser.CloseWithContext(closeContext)
    }

    closer, isCloser := instance.output.(io.Closer)
    if false == isCloser || true == exception.IsNil(closer) {
        return nil
    }

    instance.closed.Store(true)

    return closer.Close()
}

/* Closed reports whether CloseWithContext closed the underlying writer, after which every Log call is dropped. */
func (instance *jsonLogger) Closed() bool {
    return instance.closed.Load()
}

/* Enabled answers with the arithmetic Log applies: a level below the threshold is dropped and an invalid level weighs as error. A closed logger reports nothing enabled. */
func (instance *jsonLogger) Enabled(level loggingcontract.Level) bool {
    if true == instance.closed.Load() {
        return false
    }

    return effectivePriorityForLevel(level) >= priorityForLevel(instance.minLevel)
}

func (instance *jsonLogger) CauseChainDepth() int {
    return instance.causeChainDepth
}

var _ loggingcontract.Logger = (*jsonLogger)(nil)

/* a deep enough acyclic context would overflow the goroutine stack, a fatal error no recover reaches */
const normalizeJsonContextMaxDepth = 10000

const normalizeJsonContextDefaultDepth = 9_990

/* the cycle and depth markers keep what reaches the encoder finite: a surviving cycle would route the record into the fmt fallback, and fmt has no cycle detection */
const normalizeJsonContextCycleMarker = textvalue.CycleMarker
const normalizeJsonContextDepthMarker = "<depth limit>"

/* the plain shapes the walk descends into; a defined type over one of them is converted, which keeps the backing pointer the cycle keying reads */
var plainJsonContextMapType = reflect.TypeOf(map[string]any(nil))
var plainJsonContextSliceType = reflect.TypeOf([]any(nil))

/* the length distinguishes two slices that share a backing array, which are the same container for the walk only when they span the same elements */
type jsonContextVisitKey struct {
    pointer uintptr
    length  uintptr
}

func normalizeJsonContext(input map[string]any, maxDepth int) map[string]any {
    if nil == input {
        return map[string]any{}
    }

    return normalizeJsonMap(input, maxDepth, map[jsonContextVisitKey]struct{}{})
}

func normalizeJsonMap(input map[string]any, remainingDepth int, seen map[jsonContextVisitKey]struct{}) map[string]any {
    normalized := make(map[string]any, len(input))

    for key, value := range input {
        normalized[key] = normalizeJsonValue(value, remainingDepth, seen)
    }

    return normalized
}

/* normalizeJsonContextMap keys containers on the current path only, so a map named from two sibling keys is a lattice, not a cycle, and renders whole. */
func normalizeJsonContextMap(
    value map[string]any,
    remainingDepth int,
    seen map[jsonContextVisitKey]struct{},
) any {
    return normalizeJsonContextMapVisitedAs(value, jsonContextVisitKey{pointer: reflect.ValueOf(value).Pointer()}, remainingDepth, seen)
}

/* a copied map is keyed on the container it was copied from: the copy is new at every level, so its own address would never repeat */
func normalizeJsonContextMapVisitedAs(
    value map[string]any,
    key jsonContextVisitKey,
    remainingDepth int,
    seen map[jsonContextVisitKey]struct{},
) any {
    if _, visited := seen[key]; true == visited {
        return normalizeJsonContextCycleMarker
    }

    seen[key] = struct{}{}
    defer delete(seen, key)

    return normalizeJsonMap(value, remainingDepth-1, seen)
}

func normalizeJsonContextSlice(
    value []any,
    remainingDepth int,
    seen map[jsonContextVisitKey]struct{},
) any {
    return normalizeJsonContextSliceVisitedAs(value, reflect.ValueOf(value).Pointer(), remainingDepth, seen)
}

/* a copied slice is keyed on the backing array it was copied from; an array copied by value has no address and cannot hold itself */
func normalizeJsonContextSliceVisitedAs(
    value []any,
    pointer uintptr,
    remainingDepth int,
    seen map[jsonContextVisitKey]struct{},
) any {
    if 0 != pointer {
        key := jsonContextVisitKey{pointer: pointer, length: uintptr(len(value)) + 1}
        if _, visited := seen[key]; true == visited {
            return normalizeJsonContextCycleMarker
        }

        seen[key] = struct{}{}
        defer delete(seen, key)
    }

    normalized := make([]any, len(value))
    for index, element := range value {
        normalized[index] = normalizeJsonValue(element, remainingDepth-1, seen)
    }

    return normalized
}

/* rendersItsOwnJson answers whether the encoder renders the value through a method of its own rather than by its shape: a value that answers it is not a container the walk descends into, at any depth, whatever its underlying type */
func rendersItsOwnJson(value any) bool {
    if _, isMarshaler := value.(json.Marshaler); true == isMarshaler {
        return true
    }

    _, isTextMarshaler := value.(encoding.TextMarshaler)

    return isTextMarshaler
}

/* jsonContextContainerKind names the plain shape the walk answered a value as; the container travels as a struct, since boxing a slice header into an interface would allocate per container on the hot path */
type jsonContextContainerKind int

const (
    jsonContextContainerNone jsonContextContainerKind = iota
    jsonContextContainerMap
    jsonContextContainerSlice
    jsonContextContainerMapSlice
)

type jsonContextContainer struct {
    kind          jsonContextContainerKind
    mapValue      map[string]any
    sliceValue    []any
    mapSliceValue []map[string]any
}

/* a defined type over a plain shape, such as the exception contract's Context, is converted, keeping the backing pointer */
func plainJsonContextContainer(value any) jsonContextContainer {
    switch typedValue := value.(type) {
    case map[string]any:
        return jsonContextContainer{kind: jsonContextContainerMap, mapValue: typedValue}

    /* the exception contract's Context is an alias of this one, so the single case covers both packages' context maps */
    case loggingcontract.Context:
        return jsonContextContainer{kind: jsonContextContainerMap, mapValue: typedValue}

    case []any:
        return jsonContextContainer{kind: jsonContextContainerSlice, sliceValue: typedValue}

    case []map[string]any:
        return jsonContextContainer{kind: jsonContextContainerMapSlice, mapSliceValue: typedValue}
    }

    if true == rendersItsOwnJson(value) {
        return jsonContextContainer{kind: jsonContextContainerNone}
    }

    reflectedValue := reflect.ValueOf(value)
    switch reflectedValue.Kind() {
    case reflect.Map:
        if true == reflectedValue.Type().ConvertibleTo(plainJsonContextMapType) {
            return jsonContextContainer{
                kind:     jsonContextContainerMap,
                mapValue: reflectedValue.Convert(plainJsonContextMapType).Interface().(map[string]any),
            }
        }
    case reflect.Slice:
        if true == reflectedValue.Type().ConvertibleTo(plainJsonContextSliceType) {
            return jsonContextContainer{
                kind:       jsonContextContainerSlice,
                sliceValue: reflectedValue.Convert(plainJsonContextSliceType).Interface().([]any),
            }
        }
    }

    return jsonContextContainer{kind: jsonContextContainerNone}
}

/* the encoder marshals an error as an empty object */
func normalizeJsonValue(value any, remainingDepth int, seen map[jsonContextVisitKey]struct{}) any {
    if nil == value {
        return nil
    }

    switch textValue := value.(type) {
    case string:
        return internal.RedactUrlUserInfoInText(textValue)

    case []string:
        return redactedTextList(textValue)

    /* a number the encoder writes as is, which the defined-string redaction below would quote */
    case json.Number:
        return textValue
    }

    if 0 >= remainingDepth {
        /* the floor bounds the descent, not the conversion: an error at the floor still renders as its message */
        if err, ok := value.(error); true == ok && false == exception.IsNil(err) {
            if _, isMarshaler := value.(json.Marshaler); false == isMarshaler {
                return internal.RedactUrlUserInfoInText(recoveredErrorMessage(err))
            }
        }

        /* a container at the floor is not handed on, since nothing has walked it for a cycle; a scalar passes through */
        if jsonContextContainerNone != plainJsonContextContainer(value).kind {
            return normalizeJsonContextDepthMarker
        }

        return stringShapedValueAtTheFloor(value)
    }

    if err, ok := value.(error); true == ok {
        if true == exception.IsNil(err) {
            return nil
        }

        /* an error that marshals itself keeps its structural rendering; every other error renders as its message */
        if _, isMarshaler := value.(json.Marshaler); true == isMarshaler {
            return value
        }

        return internal.RedactUrlUserInfoInText(recoveredErrorMessage(err))
    }

    container := plainJsonContextContainer(value)
    switch container.kind {
    case jsonContextContainerMap:
        return normalizeJsonContextMap(container.mapValue, remainingDepth, seen)

    case jsonContextContainerSlice:
        return normalizeJsonContextSlice(container.sliceValue, remainingDepth, seen)

    case jsonContextContainerMapSlice:
        normalized := make([]any, len(container.mapSliceValue))
        for index, element := range container.mapSliceValue {
            normalized[index] = normalizeJsonValue(element, remainingDepth-1, seen)
        }

        return normalized
    }

    return normalizeStringShapedValue(value, remainingDepth, seen)
}

/* the plain shapes do not reach these: a defined string is redacted, every other container walked */
func normalizeStringShapedValue(value any, remainingDepth int, seen map[jsonContextVisitKey]struct{}) any {
    if true == rendersItsOwnJson(value) {
        return value
    }

    reflectedValue := reflect.ValueOf(value)
    switch reflectedValue.Kind() {
    case reflect.String:
        return internal.RedactUrlUserInfoInText(reflectedValue.String())

    case reflect.Map:
        if true == reflectedValue.IsNil() {
            return value
        }

        if reflect.String != reflectedValue.Type().Key().Kind() {
            return normalizeEncodedValue(value, remainingDepth, seen)
        }

        if _, keyRendersItself := reflect.New(reflectedValue.Type().Key()).Elem().Interface().(encoding.TextMarshaler); true == keyRendersItself {
            return normalizeEncodedValue(value, remainingDepth, seen)
        }

        copied := make(map[string]any, reflectedValue.Len())
        iterator := reflectedValue.MapRange()
        for true == iterator.Next() {
            copied[iterator.Key().String()] = iterator.Value().Interface()
        }

        return normalizeJsonContextMapVisitedAs(copied, jsonContextVisitKey{pointer: reflectedValue.Pointer()}, remainingDepth, seen)

    case reflect.Slice, reflect.Array:
        if reflect.Uint8 == reflectedValue.Type().Elem().Kind() || (reflect.Slice == reflectedValue.Kind() && true == reflectedValue.IsNil()) {
            return value
        }

        copied := make([]any, reflectedValue.Len())
        for index := range copied {
            copied[index] = reflectedValue.Index(index).Interface()
        }

        originalPointer := uintptr(0)
        if reflect.Slice == reflectedValue.Kind() {
            originalPointer = reflectedValue.Pointer()
        }

        return normalizeJsonContextSliceVisitedAs(copied, originalPointer, remainingDepth, seen)

    case reflect.Struct:
        return normalizeEncodedValue(value, remainingDepth, seen)

    case reflect.Pointer:
        if true == reflectedValue.IsNil() {
            return value
        }

        return normalizeEncodedValue(value, remainingDepth, seen)
    }

    return value
}

func normalizeEncodedValue(value any, remainingDepth int, seen map[jsonContextVisitKey]struct{}) any {
    encoded, marshalErr := marshalJsonContextContained(value)
    if nil != marshalErr {
        return value
    }

    decoder := json.NewDecoder(bytes.NewReader(encoded))
    decoder.UseNumber()

    var decoded any
    if decodeErr := decoder.Decode(&decoded); nil != decodeErr {
        return value
    }

    return normalizeJsonValue(decoded, remainingDepth, seen)
}

/* stringShapedValueAtTheFloor redacts a defined string type at the depth floor and writes the marker for a container no walk reached */
func stringShapedValueAtTheFloor(value any) any {
    if true == rendersItsOwnJson(value) {
        return value
    }

    reflectedValue := reflect.ValueOf(value)
    switch reflectedValue.Kind() {
    case reflect.String:
        return internal.RedactUrlUserInfoInText(reflectedValue.String())

    case reflect.Map:
        return normalizeJsonContextDepthMarker

    case reflect.Slice, reflect.Array:
        if reflect.Uint8 != reflectedValue.Type().Elem().Kind() {
            return normalizeJsonContextDepthMarker
        }

    /* a struct or a pointer at the floor is written as the floor writes what it encodes to: a text redacted, a container the marker */
    case reflect.Struct:
        return normalizeEncodedValue(value, 0, nil)

    case reflect.Pointer:
        if false == reflectedValue.IsNil() {
            return normalizeEncodedValue(value, 0, nil)
        }
    }

    return value
}

/* redactedTextList answers the list with every entry's url user information redacted, a copy only when an entry changed, so a cause chain is written as its links are */
func redactedTextList(textList []string) []string {
    var redactedList []string
    for index, text := range textList {
        redacted := internal.RedactUrlUserInfoInText(text)
        if nil == redactedList && redacted == text {
            continue
        }

        if nil == redactedList {
            redactedList = make([]string, len(textList))
            copy(redactedList, textList[:index])
        }

        redactedList[index] = redacted
    }

    if nil == redactedList {
        return textList
    }

    return redactedList
}

/* a record is written from the recovery defers, where a second panic would pass the one being reported */
func marshalJsonContextContained(normalizedContext any) (encoded []byte, marshalErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        encoded = nil
        marshalErr = errors.New("encoding the context panicked: " + describeRecoveredValue(recoveredValue))
    }()

    return json.Marshal(normalizedContext)
}

/* not fmt, which has no cycle detection */
func renderJsonContextByKey(normalizedContext map[string]any) string {
    keyList := make([]string, 0, len(normalizedContext))
    for key := range normalizedContext {
        keyList = append(keyList, key)
    }

    sort.Strings(keyList)

    rendered := make([]byte, 0, 64)
    rendered = append(rendered, '{')

    for index, key := range keyList {
        if 0 < index {
            rendered = append(rendered, ',')
        }

        encodedKey, _ := json.Marshal(key)
        rendered = append(rendered, encodedKey...)
        rendered = append(rendered, ':')

        encodedValue, valueErr := marshalJsonContextContained(normalizedContext[key])
        if nil != valueErr {
            encodedValue, _ = json.Marshal("<unencodable: " + valueErr.Error() + ">")
        }

        rendered = append(rendered, encodedValue...)
    }

    rendered = append(rendered, '}')

    return string(rendered)
}
