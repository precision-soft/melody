package http

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestAddVary_MergesTheFieldWithTheValuesTheResponseHolds(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "body")
    response.Headers().Set("Vary", "Accept-Encoding")

    AddVary(response, HeaderAccept)
    AddVary(response, "accept")

    if "Accept-Encoding,Accept" != strings.Join(response.Headers().Values("Vary"), ",") {
        t.Fatalf("expected Accept added once beside Accept-Encoding, got %q", response.Headers().Values("Vary"))
    }

    AddVary(nil, HeaderAccept)
}
