package http

import (
    "strings"
    "testing"
)

func TestDebugErrorMessage_ContainsAPanickingError(t *testing.T) {
    message := debugErrorMessage(&panickingMessageError{})

    if false == strings.Contains(message, "error message panicked") {
        t.Fatalf("expected the contained panic note, got %q", message)
    }
}

type panickingMessageError struct{}

func (instance *panickingMessageError) Error() string {
    var m map[string]string
    m["boom"] = "boom"

    return "unreachable"
}
