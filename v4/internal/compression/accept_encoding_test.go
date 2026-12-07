package compression

import (
    "math"
    "strings"
    "testing"
)

func TestAcceptedCodingQuality_ReadsTheCodingsOwnEntryThenTheWildcard(t *testing.T) {
    cases := []struct {
        acceptEncoding string
        coding         string
        expected       float64
    }{
        {"", "gzip", 0},
        {"gzip", "gzip", 1},
        {"GZIP;Q=0.5", "gzip", 0.5},
        {"br;q=0.8, gzip;q=0.3", "br", 0.8},
        {"br;q=0.8, gzip;q=0.3", "gzip", 0.3},
        {"*;q=0.4", "br", 0.4},
        {"*;q=0.4, br;q=0", "br", 0},
        {"gzip;q=0", "gzip", 0},
        {"deflate", "gzip", 0},
        {"gzip;q=0.5, gzip;q=0", "gzip", 0.5},
        {"gzip;q=0, gzip;q=0.5", "gzip", 0.5},
        {"gzip;q=2", "gzip", 0},
        {"gzip;q=2, *", "gzip", 1},
        {`gzip;note="a,b";q=0.5`, "gzip", 0.5},
    }

    for _, testCase := range cases {
        if 1e-9 < math.Abs(testCase.expected-AcceptedCodingQuality(testCase.acceptEncoding, testCase.coding)) {
            t.Fatalf("AcceptedCodingQuality(%q, %q) = %v, want %v", testCase.acceptEncoding, testCase.coding, AcceptedCodingQuality(testCase.acceptEncoding, testCase.coding), testCase.expected)
        }
    }
}

func TestAcceptedCodingQuality_ACutHeaderAnswersZero(t *testing.T) {
    entries := make([]string, 0, 70)
    entries = append(entries, "*;q=1")
    for 63 > len(entries) {
        entries = append(entries, "x-filler")
    }
    entries = append(entries, "gzip;q=0", "br")

    if 0 != AcceptedCodingQuality(strings.Join(entries, ","), "br") {
        t.Fatalf("expected a header past the member cap to answer 0")
    }
}

func TestAcceptsCoding_IsAQualityAboveZero(t *testing.T) {
    if false == AcceptsCoding("gzip;q=0.001", "gzip") || true == AcceptsCoding("gzip;q=0", "gzip") {
        t.Fatalf("expected a coding accepted exactly when its weight is above 0")
    }
}
