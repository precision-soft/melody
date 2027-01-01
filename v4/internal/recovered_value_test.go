package internal

import (
    "errors"
    "runtime/debug"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

type recoveredValuePlainPanic struct{}

func (instance recoveredValuePlainPanic) Error() string {
    panic("rendering exploded")
}

/* recoveredValueNestedPanic panics with a value whose own Error panics, the one input fmt does not contain */
type recoveredValueNestedPanic struct{}

func (instance recoveredValueNestedPanic) Error() string {
    panic(recoveredValuePlainPanic{})
}

func TestDescribeRecoveredValue_RendersAnOrdinaryValue(t *testing.T) {
    if "boom" != DescribeRecoveredValue("boom") {
        t.Fatalf("expected the value's own rendering, got %q", DescribeRecoveredValue("boom"))
    }
}

func TestDescribeRecoveredValue_NamesByTypeAValueWhoseRenderingPanicsTwice(t *testing.T) {
    text := DescribeRecoveredValue(recoveredValueNestedPanic{})

    if false == strings.Contains(text, "internal.recoveredValueNestedPanic") || false == strings.Contains(text, "rendering panicked") {
        t.Fatalf("expected the value to be named by its type, got %q", text)
    }
}

func TestDescribeRecoveredValue_RendersAMapThatHoldsItselfWithTheCycleMarker(t *testing.T) {
    previous := debug.SetMaxStack(64 << 20)
    defer debug.SetMaxStack(previous)

    cyclic := map[string]any{"name": "loop"}
    cyclic["self"] = cyclic

    if text := DescribeRecoveredValue(cyclic); "map[name:loop self:<cycle>]" != text {
        t.Fatalf("expected the cycle rendered as the marker, got %q", text)
    }
}

func TestRecoverToError_ANilRecoveryIsNotAFailure(t *testing.T) {
    if nil != RecoverToError(nil) {
        t.Fatalf("expected a nil recovery to yield no error")
    }
}

func TestRecoverToError_ARecoveredErrorTravelsUnchanged(t *testing.T) {
    original := exception.NewError("the handler refused", map[string]any{"serviceName": "app.thing"}, nil)

    recovered := RecoverToError(original)

    if error(original) != recovered {
        t.Fatalf("expected the recovered error to travel unchanged, got %#v", recovered)
    }

    plain := errors.New("a plain failure")
    if plain != RecoverToError(plain) {
        t.Fatalf("expected a plain error to travel unchanged too")
    }
}

func TestRecoverToError_AStringPanicBecomesTheMessage(t *testing.T) {
    recovered := RecoverToError("the handler gave up")

    if nil == recovered {
        t.Fatalf("expected a string panic to yield an error")
    }

    if "the handler gave up" != recovered.Error() {
        t.Fatalf("unexpected message: %q", recovered.Error())
    }
}

func TestRecoverToError_AnyOtherValueIsRenderedIntoTheContext(t *testing.T) {
    recovered := RecoverToError(42)

    if nil == recovered {
        t.Fatalf("expected a non-error non-string panic to yield an error")
    }

    if "panic recovered" != recovered.Error() {
        t.Fatalf("unexpected message: %q", recovered.Error())
    }

    var typedError *exception.Error
    if false == errors.As(recovered, &typedError) {
        t.Fatalf("expected a melody error, got %T", recovered)
    }

    renderedValue, exists := typedError.Context()["value"].(string)
    if false == exists || false == strings.Contains(renderedValue, "42") {
        t.Fatalf("expected the panic value to be rendered into the context, got %#v", typedError.Context()["value"])
    }
}

func TestRecoverToError_NormalizesATypedNilErrorToTheGenericBranch(t *testing.T) {
    var typedNil *exception.Error

    recovered := RecoverToError(typedNil)
    if nil == recovered {
        t.Fatal("expected the typed nil panic value to still answer an error")
    }

    defer func() {
        if recoveredValue := recover(); nil != recoveredValue {
            t.Fatalf("expected the normalized error's Error() to be safe, got panic %v", recoveredValue)
        }
    }()

    if "" == recovered.Error() {
        t.Fatal("expected the normalized error to carry a message")
    }
}
