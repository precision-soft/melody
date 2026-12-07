package legacyv3

import (
    "encoding/json"
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func TestTranslateSessionSnapshot_ARefusalNamesTheEntryByPositionNeverByItsIdOrKeyAndAlike(t *testing.T) {
    object := map[string]json.RawMessage{
        "live-session-a": json.RawMessage(`{"data":{},"expiresAt":"2026-12-06T00:00:00Z"}`),
        "live-session-b": json.RawMessage(`{"live-session-inner":1}`),
        "live-session-c": json.RawMessage(`{"another-inner":1}`),
    }

    for attempt := 0; 20 > attempt; attempt++ {
        _, translateErr := translateSessionSnapshot(object)

        refusal, isRefusal := translateErr.(*exception.Error)
        if false == isRefusal {
            t.Fatalf("expected a refusal, got %v", translateErr)
        }

        rendered := fmt.Sprintf("%v %v", refusal.Message(), refusal.Context())
        if true == strings.Contains(rendered, "live-session") || true == strings.Contains(rendered, "another-inner") {
            t.Fatalf("expected no session id or key in the refusal, got %s", rendered)
        }

        if 1 != refusal.Context()["entry"] || 3 != refusal.Context()["entries"] {
            t.Fatalf("expected the first refused entry in id order named by its position, got %v", refusal.Context())
        }
    }
}
