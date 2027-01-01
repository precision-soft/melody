package output

import (
    "bytes"
    "encoding/json"
    "errors"
    "fmt"
    "math"
    "strconv"
    "strings"
    "testing"
    "time"
)

func TestRender_AnErrorShowsNoUrlPasswordInAnyFormat(t *testing.T) {
    const text = "copy from postgres://app:s3cret@legacy:5432/shop refused"

    for _, format := range []Format{FormatJson, FormatJsonPretty, FormatTable} {
        envelope := NewEnvelope(NewMeta("db:migrate", MetaConfig{}))
        details := map[string]any{"text": text, "error": errors.New(text), "chain": []string{text}, "nested": map[string]any{"list": []any{text}}, "errors": []error{errors.New(text)}, "byName": map[string]error{"first": errors.New(text)}, "keyed": map[any]any{1: text, 2: math.NaN()}, "holder": struct{ Err error }{errors.New(text)}, "byUrl": map[string]int{text: 1}, text: "key"}
        envelope.Error = NewError("failed", text, ErrorConfig{Details: details, Cause: NewErrorCause(text, map[string]any{"chain": []string{text}})})

        var buffer bytes.Buffer
        renderErr := Render(&buffer, envelope, Options{Format: format})
        if nil == renderErr {
            t.Fatalf("%s: expected the reported failure answered", format)
        }

        if true == strings.Contains(buffer.String(), "s3cret") || false == strings.Contains(buffer.String(), "legacy:5432") {
            t.Fatalf("%s: expected the password alone withheld, got %s", format, buffer.String())
        }

        if text != details["text"] || text != envelope.Error.Message {
            t.Fatalf("%s: expected the caller's envelope left as it was", format)
        }
    }
}

type panickingMarshaler struct{}

func (instance panickingMarshaler) MarshalJSON() ([]byte, error) {
    panic("no json")
}

func TestRender_ADetailTheEncoderRefusesKeepsTheDocument(t *testing.T) {
    cycle := map[string]any{}
    cycle["self"] = cycle

    envelope := NewEnvelope(NewMeta("db:migrate", MetaConfig{}))
    envelope.Error = NewError("failed", "migration refused", ErrorConfig{Details: map[string]any{
        "ratio":    math.NaN(),
        "channel":  make(chan int),
        "keyed":    map[any]any{1: "a"},
        "cycle":    cycle,
        "panics":   panickingMarshaler{},
        "error":    errors.New("inner"),
        "attempts": 3,
    }})

    var buffer bytes.Buffer
    _ = Render(&buffer, envelope, Options{Format: FormatJson})

    var document struct {
        Error struct {
            Message string         `json:"message"`
            Details map[string]any `json:"details"`
        } `json:"error"`
    }
    if decodeErr := json.Unmarshal(buffer.Bytes(), &document); nil != decodeErr {
        t.Fatalf("expected a document, got %q: %v", buffer.String(), decodeErr)
    }

    details := document.Error.Details
    if "migration refused" != document.Error.Message || "NaN" != details["ratio"] || "inner" != details["error"] || float64(3) != details["attempts"] || false == strings.Contains(buffer.String(), `"keyed":{"1":"a"}`) {
        t.Fatalf("expected the failure and its readable details, got %s", buffer.String())
    }

    for _, key := range []string{"channel", "panics"} {
        if text, isText := details[key].(string); false == isText || false == strings.Contains(text, "cannot be") {
            t.Fatalf("expected %s named as unprintable, got %v", key, details[key])
        }
    }
}

func TestRender_ADetailThatHoldsItselfIsPrintedInTheTableFormat(t *testing.T) {
    cycle := map[string]any{}
    cycle["self"] = cycle

    envelope := NewEnvelope(NewMeta("db:migrate", MetaConfig{}))
    envelope.Error = NewError("failed", "refused", ErrorConfig{Details: map[string]any{"cycle": cycle}})

    var buffer bytes.Buffer
    _ = Render(&buffer, envelope, Options{Format: FormatTable})

    if false == strings.Contains(buffer.String(), "<cycle>") {
        t.Fatalf("expected the cycle named, got %s", buffer.String())
    }
}

func TestPrintableDetails_ValuesThatShareOneAnotherEnd(t *testing.T) {
    shared := make([]map[string]any, 12)
    for index := range shared {
        shared[index] = map[string]any{}
    }
    for _, holder := range shared {
        for index, held := range shared {
            holder[strconv.Itoa(index)] = held
        }
    }

    startedAt := time.Now()
    _ = printableDetails(map[string]any{"shared": shared[0]}, true)
    if elapsed := time.Since(startedAt); 2*time.Second < elapsed {
        t.Fatalf("expected the walk ended by its budget, took %s", elapsed)
    }
}

func TestPrintableDetails_KeysKeepTheirNamesAndTheirNumber(t *testing.T) {
    prefix := []any{"a", nil}
    prefix[1] = prefix[:1]

    printable := printableDetails(
        map[string]any{
            "byUrl":      map[string]int{"postgres://a:one@db/x": 1, "postgres://b:two@db/x": 2},
            "byDuration": map[time.Duration]int{time.Second: 1},
            "prefix":     prefix,
        },
        true,
    )

    byUrl := printable["byUrl"].(map[string]any)
    if 1 != byUrl["postgres://xxxxx@db/x"] || 2 != byUrl["postgres://xxxxx@db/x (2)"] {
        t.Fatalf("expected both entries kept in order, got %v", byUrl)
    }

    if byDuration := printable["byDuration"].(map[string]any); 1 != byDuration["1000000000"] {
        t.Fatalf("expected the key the encoder writes, got %v", byDuration)
    }

    if text := fmt.Sprint(printable["prefix"]); "[a [a]]" != text {
        t.Fatalf("expected a slice holding its own prefix printed, got %s", text)
    }
}

func TestPrintableDetails_ALongListIsPrintedWhole(t *testing.T) {
    values := make([]int, 12000)
    rows := make([]map[string]int, 12000)
    for index := range rows {
        rows[index] = map[string]int{"id": index}
    }

    encoded, marshalErr := json.Marshal(printableDetails(map[string]any{"values": values, "rows": rows}, true))
    if nil != marshalErr || true == strings.Contains(string(encoded), "size limit") {
        t.Fatalf("expected every value printed, got %v and %d bytes", marshalErr, len(encoded))
    }
}

func TestPrintableDetails_RowsThatShareAValueArePrintedWhole(t *testing.T) {
    shared := map[string]int{"kind": 1}
    rows := make([]map[string]any, 6000)
    for index := range rows {
        rows[index] = map[string]any{"id": index, "meta": shared}
    }

    encoded, marshalErr := json.Marshal(printableDetails(map[string]any{"rows": rows}, true))
    if nil != marshalErr || true == strings.Contains(string(encoded), "size limit") {
        t.Fatalf("expected every row printed whole, got %v and %d bytes", marshalErr, len(encoded))
    }
}

func TestPrintableDetails_ArraysThatHoldOneAnotherEnd(t *testing.T) {
    var value any = 1
    for range 60 {
        value = [2]any{value, value}
    }

    startedAt := time.Now()
    _ = printableDetails(map[string]any{"value": value}, true)
    if elapsed := time.Since(startedAt); 2*time.Second < elapsed {
        t.Fatalf("expected the walk ended by its budget, took %s", elapsed)
    }
}
