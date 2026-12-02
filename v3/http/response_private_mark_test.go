package http

import (
    nethttp "net/http"
    "testing"

    "github.com/precision-soft/melody/v3/internal/testhelper"
)

func TestMarkResponsePrivate_MarksTheRequest(t *testing.T) {
    request := testhelper.NewHttpTestRequest(nethttp.MethodGet, "http://example.com/a.txt")

    if true == ResponseMarkedPrivate(request) {
        t.Fatalf("expected a fresh request unmarked")
    }

    if markErr := MarkResponsePrivate(request); nil != markErr {
        t.Fatalf("unexpected mark error: %v", markErr)
    }

    if false == ResponseMarkedPrivate(request) {
        t.Fatalf("expected the request marked")
    }
}

func TestMarkResponsePrivate_RefusesANilRequest(t *testing.T) {
    markErr := MarkResponsePrivate(nil)
    if nil == markErr || "request is nil in mark response private" != markErr.Error() {
        t.Fatalf("expected the nil request refused, got %v", markErr)
    }

    if true == ResponseMarkedPrivate(nil) {
        t.Fatalf("expected a nil request unmarked")
    }
}

func TestResponseMarkedPrivate_ReadsOnlyATrueMark(t *testing.T) {
    request := testhelper.NewHttpTestRequest(nethttp.MethodGet, "http://example.com/a.txt")

    request.Attributes().Set(requestAttributePrivateResponse, "true")
    if true == ResponseMarkedPrivate(request) {
        t.Fatalf("expected a value other than a bool read as unmarked")
    }

    request.Attributes().Set(requestAttributePrivateResponse, false)
    if true == ResponseMarkedPrivate(request) {
        t.Fatalf("expected false read as unmarked")
    }
}
