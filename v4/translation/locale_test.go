package translation

import (
    "testing"
)

func TestRomanianPluralCategory(t *testing.T) {
    cases := []struct {
        number   float64
        expected string
    }{
        {0, "few"},
        {1, "one"},
        {2, "few"},
        {19, "few"},
        {20, "other"},
        {21, "other"},
        {100, "other"},
        {101, "few"},
        {119, "few"},
        {120, "other"},
        {201, "few"},
        {1001, "few"},
        {1.5, "few"},
    }

    for _, testCase := range cases {
        result := pluralCategory("ro", testCase.number)
        if testCase.expected != result {
            t.Fatalf("pluralCategory(ro, %v) = %q, want %q", testCase.number, result, testCase.expected)
        }
    }
}

func TestCanonicalLocale(t *testing.T) {
    for input, expected := range map[string]string{"": "", "EN": "en", "en-us": "en-US", "sr-latn-rs": "sr-Latn-RS", "es-419": "es-419", "de_de": "de_DE", "en-US-POSIX": "en-US-posix", "x": "x", "en-A1B2": "en-a1b2", "en-X1": "en-x1", "de-1901": "de-1901", "en-": "en-", "-us": "-US", "en--us": "en--US", "en-u-CA-gregory": "en-u-ca-gregory", "en-x-latn": "en-x-latn", "x-ab": "x-ab", "de-de-u-co-phonebk": "de-DE-u-co-phonebk", "\u212ao": "\u212ao", "x\xff": "x\xff", "Äb-ÄB": "Äb-Äb"} {
        if result := canonicalLocale(input); expected != result {
            t.Fatalf("expected %q for %q, got %q", expected, input, result)
        }
    }
}
