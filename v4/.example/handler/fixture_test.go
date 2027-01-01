package handler

import (
    "io"
    "testing"
)

func bodyOf(t *testing.T, reader io.Reader) string {
    t.Helper()

    if nil == reader {
        return ""
    }

    body, readErr := io.ReadAll(reader)
    if nil != readErr {
        t.Fatalf("read body: %v", readErr)
    }

    return string(body)
}
