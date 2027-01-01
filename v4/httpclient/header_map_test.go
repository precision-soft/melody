package httpclient

import (
    "strings"
    "testing"
)

func TestCanonicalizeHeaderMap_CanonicalizesTheKeys(t *testing.T) {
    canonical, err := canonicalizeHeaderMap(map[string]string{"x-api-key": "secret"})

    if nil != err || "secret" != canonical["X-Api-Key"] {
        t.Fatalf("expected the key canonicalized, got %#v (%v)", canonical, err)
    }
}

func TestCanonicalizeHeaderMap_AnswersTheCollisionAsAnErrorAndNoMap(t *testing.T) {
    canonical, err := canonicalizeHeaderMap(map[string]string{
        "x-api-key": "old",
        "X-Api-Key": "new",
    })

    if nil == err {
        t.Fatal("expected the collision to be refused")
    }

    if false == strings.Contains(err.Error(), "collide") {
        t.Fatalf("expected the refusal to name the collision, got %v", err)
    }

    if nil != canonical {
        t.Fatalf("expected no map beside the refusal, got %#v", canonical)
    }
}

func TestCanonicalizeHeaderMap_RefusesAHeaderTheTransportWrites(t *testing.T) {
    for _, key := range []string{"host", "Content-Length", "transfer-encoding", "Trailer"} {
        canonical, err := canonicalizeHeaderMap(map[string]string{key: "value"})

        if nil == err || "the header is written by the transport, which drops the value given" != err.Message() || nil != canonical {
            t.Fatalf("expected %q refused, got %#v (%v)", key, canonical, err)
        }
    }
}

func TestTransportOwnedHeaderNames_HoldEveryHeaderTheTransportWrites(t *testing.T) {
    for name := range transportWrittenHeaderNames {
        if false == transportOwnedHeaderNames[name] {
            t.Fatalf("expected %s, written by the transport, refused as a signed header too", name)
        }
    }

    if len(transportWrittenHeaderNames)+6 != len(transportOwnedHeaderNames) {
        t.Fatalf("expected the hop headers added to the written ones, got %d names", len(transportOwnedHeaderNames))
    }
}
