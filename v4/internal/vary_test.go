package internal

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestAddVaryField_AddsTheFieldOnceAndKeepsTheOtherValues(t *testing.T) {
    headers := nethttp.Header{}
    headers.Add("Vary", "Accept-Encoding, Origin")

    AddVaryField(headers, "Accept")
    AddVaryField(headers, "accept")
    AddVaryField(headers, "Origin")

    if "Accept-Encoding, Origin,Accept" != strings.Join(headers.Values("Vary"), ",") {
        t.Fatalf("expected Accept added once beside the values held, got %q", headers.Values("Vary"))
    }
}

func TestAddVaryField_LeavesAVaryOfEveryFieldAlone(t *testing.T) {
    headers := nethttp.Header{}
    headers.Set("Vary", "*")

    AddVaryField(headers, "Accept")

    if 1 != len(headers.Values("Vary")) || "*" != headers.Get("Vary") {
        t.Fatalf("expected the wildcard alone, got %q", headers.Values("Vary"))
    }
}
