package compression

import (
    "compress/gzip"
    nethttp "net/http"
    "testing"
)

type ruleCase struct {
    name      string
    candidate Candidate
    rules     Rules
    expected  Refusal
}

func ruleCases() []ruleCase {
    defaultRules := Rules{ExcludedContentTypes: DefaultExcludedContentTypes(), MinimumSize: 1024}
    headers := func(pairs ...string) nethttp.Header {
        result := nethttp.Header{}
        for index := 0; index+1 < len(pairs); index = index + 2 {
            result.Add(pairs[index], pairs[index+1])
        }

        return result
    }

    return []ruleCase{
        {"text accepted", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip"}, defaultRules, RefusalNone},
        {"credentials refused", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip", RequestCarriesCredentials: true}, defaultRules, RefusalCredentials},
        {"credentials admitted", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip", RequestCarriesCredentials: true}, Rules{ExcludedContentTypes: DefaultExcludedContentTypes(), CredentialsAdmitted: true, MinimumSize: 1024}, RefusalNone},
        {"already encoded", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css", "Content-Encoding", "br"), AcceptEncoding: "gzip"}, defaultRules, RefusalAlreadyEncoded},
        {"partial content status", Candidate{StatusCode: 206, Headers: headers("Content-Type", "multipart/byteranges; boundary=b"), AcceptEncoding: "gzip"}, defaultRules, RefusalPartialContent},
        {"content range", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css", "Content-Range", "bytes 0-1/2"), AcceptEncoding: "gzip"}, defaultRules, RefusalPartialContent},
        {"no-transform", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css", "Cache-Control", "public, No-Transform"), AcceptEncoding: "gzip"}, defaultRules, RefusalNoTransform},
        {"excluded type without case", Candidate{StatusCode: 200, Headers: headers("Content-Type", "IMAGE/PNG"), AcceptEncoding: "gzip"}, defaultRules, RefusalExcludedContentType},
        {"not accepted", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip;q=0, br"}, defaultRules, RefusalNotAccepted},
        {"below the minimum", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css", "Content-Length", "1023"), AcceptEncoding: "gzip"}, defaultRules, RefusalBelowMinimumSize},
        {"no content", Candidate{StatusCode: 204, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip"}, defaultRules, RefusalBodilessStatus},
        {"not modified", Candidate{StatusCode: 304, Headers: headers("Content-Type", "text/css"), AcceptEncoding: "gzip"}, defaultRules, RefusalBodilessStatus},
        {"at the minimum", Candidate{StatusCode: 200, Headers: headers("Content-Type", "text/css", "Content-Length", "1024"), AcceptEncoding: "gzip"}, defaultRules, RefusalNone},
    }
}

func TestRules_Decide(t *testing.T) {
    for _, testCase := range ruleCases() {
        if testCase.expected != testCase.rules.Decide(testCase.candidate) {
            t.Fatalf("%s: expected %q, got %q", testCase.name, testCase.expected, testCase.rules.Decide(testCase.candidate))
        }
    }
}

func TestResolveExcludedContentTypes_NilIsTheDefaultFamilyAndAListIsCopied(t *testing.T) {
    if 6 != len(ResolveExcludedContentTypes(nil)) || 0 != len(ResolveExcludedContentTypes([]string{})) {
        t.Fatalf("expected nil to read as the default family and an empty list as none")
    }

    configured := []string{"text/"}
    resolved := ResolveExcludedContentTypes(configured)
    configured[0] = "image/"

    if "text/" != resolved[0] {
        t.Fatalf("expected the resolved list to be a copy")
    }
}

func TestResolveLevel_ReadsZeroAsTheDefaultAndRefusesOutsideTheRange(t *testing.T) {
    if level, _ := ResolveLevel(0, "Field"); gzip.DefaultCompression != level {
        t.Fatalf("expected 0 to read as the default level, got %d", level)
    }

    if level, _ := ResolveLevel(gzip.HuffmanOnly, "Field"); gzip.HuffmanOnly != level {
        t.Fatalf("expected HuffmanOnly kept, got %d", level)
    }

    for _, level := range []int{gzip.HuffmanOnly - 1, gzip.BestCompression + 1} {
        if _, levelErr := ResolveLevel(level, "Field"); nil == levelErr {
            t.Fatalf("expected %d refused", level)
        }
    }
}
