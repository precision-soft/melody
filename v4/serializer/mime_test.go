package serializer

import (
    "testing"
)

func TestNormalizeMime_StripsParametersAndLowercases(t *testing.T) {
    if "application/json" != normalizeMime("Application/Json; charset=utf-8") {
        t.Fatalf("unexpected mime")
    }
}

func TestParseAcceptHeader_SortsByQualityDescending(t *testing.T) {
    values, _ := parseAcceptHeader("text/plain;q=0.2, application/json;q=0.9", serializerManagerMaxAcceptMembersRule.Default)

    if 2 != len(values) {
        t.Fatalf("unexpected length")
    }

    if "application/json" != values[0].mime {
        t.Fatalf("expected json first")
    }
    if "text/plain" != values[1].mime {
        t.Fatalf("expected text second")
    }
}

func TestParseAcceptHeader_DropsAMemberWithAMalformedQuality(t *testing.T) {
    values, _ := parseAcceptHeader("application/json;q=abc, text/plain;q=0.5", serializerManagerMaxAcceptMembersRule.Default)

    if 1 != len(values) {
        t.Fatalf("expected the malformed member to be dropped, got %d members", len(values))
    }

    if "text/plain" != values[0].mime {
        t.Fatalf("expected the valid member to survive, got %s", values[0].mime)
    }
}

func TestWildcardSubtypeMatching(t *testing.T) {
    if false == isWildcardSubtype("application/*") {
        t.Fatalf("expected wildcard subtype")
    }

    if false == matchWildcardSubtype("application/*", "application/json") {
        t.Fatalf("expected match")
    }

    if true == matchWildcardSubtype("application/*", "text/plain") {
        t.Fatalf("expected no match")
    }
}

func TestParseAcceptHeader_SkipsTheMembersThatAreNotMediaRanges(t *testing.T) {
    parsed, _ := parseAcceptHeader("application/json,,text/plain;;charset=utf-8;novalue,  ,;q=0.5", serializerManagerMaxAcceptMembersRule.Default)

    if 2 != len(parsed) {
        t.Fatalf("expected only the two real ranges to survive, got %d: %#v", len(parsed), parsed)
    }

    surviving := map[string]bool{}
    for _, member := range parsed {
        surviving[member.mime] = true
    }

    if false == surviving[MimeApplicationJson] || false == surviving[MimeTextPlain] {
        t.Fatalf("expected both real ranges to survive, got %#v", parsed)
    }

    if true == surviving[""] {
        t.Fatalf("expected no empty mime to enter the negotiation, got %#v", parsed)
    }
}

func TestAcceptQualityFor_AnswersTheHighestQualityAmongRangesOfEqualSpecificity(t *testing.T) {
    parsed, _ := parseAcceptHeader("text/html;q=0, text/html;q=0.5", serializerManagerMaxAcceptMembersRule.Default)

    quality, specificity, matched := acceptQualityFor(parsed, "text/html")
    if false == matched || 3 != specificity {
        t.Fatalf("expected an exact match, got matched=%v specificity=%d", matched, specificity)
    }

    if 0.5 != quality {
        t.Fatalf("expected the quality of the higher range, 0.5, got %v", quality)
    }
}

func TestNormalizeMime_IsIdempotent(t *testing.T) {
    for _, rawMime := range []string{
        "Application/JSON; charset=utf-8",
        "  TEXT/plain ",
        "application/json",
        "*/*",
        "text/*",
    } {
        once := normalizeMime(rawMime)
        twice := normalizeMime(once)

        if once != twice {
            t.Fatalf("expected normalizeMime to be idempotent on %q, got %q then %q", rawMime, once, twice)
        }
    }
}
