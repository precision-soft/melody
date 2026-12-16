package http

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestAddVary_MergesTheFieldWithTheValuesTheResponseHolds(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set("Vary", "Accept-Encoding")

    addVary(response, "Accept")
    addVary(response, "accept")

    if "Accept-Encoding,Accept" != strings.Join(response.Headers().Values("Vary"), ",") {
        t.Fatalf("expected Accept added once beside Accept-Encoding, got %q", response.Headers().Values("Vary"))
    }

    addVary(nil, "Accept")
}

func TestAddVary_AWildcardVaryIsLeftAlone(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set("Vary", "*")

    addVary(response, "Accept")

    if "*" != strings.Join(response.Headers().Values("Vary"), ",") {
        t.Fatalf("expected Vary: * left alone, got %q", response.Headers().Values("Vary"))
    }
}

func TestAddVary_AFieldInsideACommaJoinedLineIsNotRepeated(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set("Vary", "Accept-Encoding, Accept")

    addVary(response, "Accept")

    if "Accept-Encoding, Accept" != strings.Join(response.Headers().Values("Vary"), "|") {
        t.Fatalf("expected the comma-joined Vary line unchanged, got %q", response.Headers().Values("Vary"))
    }
}
