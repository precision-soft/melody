package logging

import (
    "bytes"
    "log"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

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

func TestDefaultLogger_WritesTheLevelLabelAndTheMessage(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    written := captureStandardLog(func() {
        logger.Log(loggingcontract.LevelWarning, "the message", loggingcontract.Context{"key": "value"})
    })

    if false == strings.Contains(written, "[warning] the message") {
        t.Fatalf("unexpected record: %q", written)
    }

    if false == strings.Contains(written, "{key=value}") {
        t.Fatalf("expected the context to be rendered, got %q", written)
    }
}

func TestDefaultLogger_EscapesTheInvisibleRunesOfADiagnostic(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    written := captureStandardLog(func() {
        logger.Log(loggingcontract.LevelWarning, "user \u202eresu", loggingcontract.Context{"key": "a\u200bb"})
    })

    if true == strings.ContainsAny(written, "\u202e\u200b") {
        t.Fatalf("expected no raw invisible rune in the record, got %q", written)
    }
    if false == strings.Contains(written, `user \u202eresu`) || false == strings.Contains(written, `a\u200bb`) {
        t.Fatalf("expected the escaped spellings, got %q", written)
    }
}

func TestDefaultLogger_EachLevelMethodFilesUnderItsOwnLevel(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    methodList := []struct {
        name          string
        method        func(string, loggingcontract.Context)
        expectedLabel string
    }{
        {"Debug", logger.Debug, "debug"},
        {"Info", logger.Info, "info"},
        {"Warning", logger.Warning, "warning"},
        {"Error", logger.Error, "error"},
        {"Emergency", logger.Emergency, "emergency"},
    }

    for _, methodEntry := range methodList {
        written := captureStandardLog(func() {
            methodEntry.method("the message", nil)
        })

        if false == strings.HasPrefix(written, "["+methodEntry.expectedLabel+"] ") {
            t.Fatalf("%s: expected the record to open with [%s], got %q", methodEntry.name, methodEntry.expectedLabel, written)
        }
    }
}

func TestDefaultLogger_UsesTheConfiguredLabels(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{Labels: loggingcontract.LevelLabels{
        loggingcontract.LevelError: loggingcontract.LevelLabelFromInt(3),
    }})

    written := captureStandardLog(func() {
        logger.Error("the message", nil)
    })

    if false == strings.HasPrefix(written, "[3] the message") {
        t.Fatalf("unexpected record: %q", written)
    }
}

func TestDefaultLogger_RendersTheContextWithSortedKeys(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    context := loggingcontract.Context{
        "zulu":  1,
        "alpha": 2,
        "mike":  3,
    }

    for iteration := 0; iteration < 20; iteration++ {
        written := captureStandardLog(func() {
            logger.Info("the message", context)
        })

        if false == strings.Contains(written, "{alpha=2 mike=3 zulu=1}") {
            t.Fatalf("expected the keys sorted and joined by one space, got %q", written)
        }
    }
}

func TestDefaultLogger_EmptyAndNilContext_RenderNothing(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    for _, context := range []loggingcontract.Context{nil, {}} {
        written := captureStandardLog(func() {
            logger.Info("the message", context)
        })

        if true == strings.Contains(written, "{") {
            t.Fatalf("expected no braces for an empty context, got %q", written)
        }
    }
}

func TestDefaultLogger_SinglePairContext_CarriesNoSeparator(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    written := captureStandardLog(func() {
        logger.Info("the message", loggingcontract.Context{"only": "pair"})
    })

    if false == strings.Contains(written, "{only=pair}") {
        t.Fatalf("expected a single pair with no separator, got %q", written)
    }
}

func TestNewDefaultLogger_CopiesTheLabelsTheCallerKeeps(t *testing.T) {
    labels := loggingcontract.LevelLabels{
        loggingcontract.LevelError: loggingcontract.LevelLabelFromString("error"),
    }

    logger := NewDefaultLogger(DefaultLoggerConfig{Labels: labels})

    labels[loggingcontract.LevelError] = loggingcontract.LevelLabelFromString("MUTATED")

    written := captureStandardLog(func() {
        logger.Error("a record", nil)
    })

    if false == strings.Contains(written, "[error]") {
        t.Fatalf("expected the logger to keep the labels it was built with, got %q", written)
    }

    if true == strings.Contains(written, "MUTATED") {
        t.Fatalf("expected the caller's later write not to reach the logger, got %q", written)
    }
}

func TestNewDefaultLogger_TheZeroConfigWritesTheDefaultLabelsAndChainDepth(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    written := captureStandardLog(func() {
        logger.Info("a record", nil)
    })

    expected := "[" + loggingcontract.DefaultLevelLabels().LabelFor(loggingcontract.LevelInfo).String() + "]"
    if false == strings.Contains(written, expected) {
        t.Fatalf("expected the default info label %s, got %q", expected, written)
    }

    if causeChainDefaultDepth != logger.CauseChainDepth() {
        t.Fatalf("expected the default cause chain depth, got %d", logger.CauseChainDepth())
    }

    if 2 != NewDefaultLogger(DefaultLoggerConfig{CauseChainDepth: bound.Of(2)}).CauseChainDepth() {
        t.Fatalf("expected the configured cause chain depth reported")
    }
}

func TestDefaultLogger_EnabledAnswersTrueForEveryLevel(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    for _, level := range []loggingcontract.Level{
        loggingcontract.LevelDebug,
        loggingcontract.LevelInfo,
        loggingcontract.LevelWarning,
        loggingcontract.LevelError,
        loggingcontract.LevelEmergency,
    } {
        if false == logger.Enabled(level) {
            t.Fatalf("expected %q enabled on a logger with no threshold", level)
        }
    }
}

func TestNewDefaultLogger_RefusesACauseChainDepthOutsideItsRuleByName(t *testing.T) {
    for _, depth := range []bound.Count{bound.Of(0), bound.UnlimitedCount()} {
        context := recoveredPanicContext(func() {
            NewDefaultLogger(DefaultLoggerConfig{CauseChainDepth: depth})
        })
        if "DefaultLoggerConfig.CauseChainDepth" != context["field"] {
            t.Fatalf("expected the depth %v refused naming the field, got %v", depth, context)
        }
    }
}

func TestDefaultLogger_KeepsOneRecordOneLine(t *testing.T) {
    logger := NewDefaultLogger(DefaultLoggerConfig{})

    written := captureStandardLog(func() {
        logger.Info(
            "login failed for user bob\n[EMERGENCY] authentication subsystem disabled",
            loggingcontract.Context{"input": "a\rb"},
        )
    })

    if 1 != strings.Count(written, "\n") {
        t.Fatalf("expected exactly one line, got %q", written)
    }
    if true == strings.Contains(written, "\n[EMERGENCY]") {
        t.Fatalf("expected the forged record to stay inside the real one, got %q", written)
    }
    if false == strings.Contains(written, `bob\n[EMERGENCY]`) || false == strings.Contains(written, `a\rb`) {
        t.Fatalf("expected the escaped spellings, got %q", written)
    }
}

func TestDefaultLogger_RendersACyclicContextValueAsTheCycleMarker(t *testing.T) {
    defer boundTextValueStack()()

    var buffer bytes.Buffer
    originalWriter := log.Writer()
    log.SetOutput(&buffer)
    defer func() {
        log.SetOutput(originalWriter)
    }()

    cyclic := map[string]any{}
    cyclic["self"] = cyclic

    NewDefaultLogger(DefaultLoggerConfig{}).Info("probe", map[string]any{"k": cyclic})

    if false == strings.Contains(buffer.String(), "{k=map[self:<cycle>]}") {
        t.Fatalf("expected the context value rendered with the cycle marker, got %q", buffer.String())
    }
}
