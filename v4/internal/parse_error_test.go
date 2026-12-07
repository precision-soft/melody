package internal

import (
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func TestParseError_CarriesScalarValuesInContext(t *testing.T) {
    for _, probe := range []struct {
        value    any
        expected any
    }{
        {value: "text", expected: "text"},
        {value: 2.5, expected: 2.5},
        {value: 42, expected: 42},
        {value: int64(43), expected: int64(43)},
    } {
        parseErr := ParseError("probe", "int", probe.value, nil)
        contextValue, exists := parseErr.Context()["value"]
        if false == exists || probe.expected != contextValue {
            t.Fatalf("expected context value %#v for %#v, got %#v (exists=%v)", probe.expected, probe.value, contextValue, exists)
        }
    }

    structErr := ParseError("probe", "int", struct{ hidden string }{hidden: "x"}, nil)
    _, exists := structErr.Context()["value"]
    if true == exists {
        t.Fatalf("expected a non-scalar value to stay out of the context")
    }
}

func TestParseError_NamesTheParameterItRefused(t *testing.T) {
    parseErr := ParseError("database.port", "int", "not-a-number", nil)

    if "database.port" != parseErr.Context()["parameterName"] {
        t.Fatalf("expected the refused parameter to be named, got %#v", parseErr.Context()["parameterName"])
    }

    if "int" != parseErr.Context()["expectedType"] {
        t.Fatalf("expected the type the caller asked for, got %#v", parseErr.Context()["expectedType"])
    }
}

func TestParseError_MessageNamesValidityWithCause(t *testing.T) {
    withoutCause := ParseError("probe", "int", "x", nil)
    if "parameter is not a 'int'" != withoutCause.Error() {
        t.Fatalf("unexpected message without cause: %q", withoutCause.Error())
    }

    withCause := ParseError("probe", "int", "x", exception.NewError("cause", nil, nil))
    if "parameter is not a valid 'int'" != withCause.Error() {
        t.Fatalf("unexpected message with cause: %q", withCause.Error())
    }
}

func TestParseError_ARefusedTextIsBoundedInTheContext(t *testing.T) {
    refused := strings.Repeat("x", 4*DiagnosticTextMaxLength)

    parseErr := ParseError("app.timeout", "duration", refused, nil)

    value, isString := parseErr.Context()["value"].(string)
    if false == isString {
        t.Fatalf("expected the refused text in the context, got %#v", parseErr.Context()["value"])
    }

    if BoundDiagnosticText(refused) != value || DiagnosticTextMaxLength+64 < len(value) {
        t.Fatalf("expected the refused text cut at %d bytes, got %d bytes", DiagnosticTextMaxLength, len(value))
    }
}
