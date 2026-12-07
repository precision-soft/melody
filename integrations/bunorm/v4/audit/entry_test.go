package audit

import (
    "testing"
)

func TestEntry_DeadLetterChangesPrefersTheMaskedJournalChangesOverTheStoredOnes(t *testing.T) {
    if "masked" != (Entry{Changes: "unmasked", journalChanges: "masked"}).deadLetterChanges() {
        t.Fatal("expected the masked journal change-set beside an unmasked trail")
    }

    if "stored" != (Entry{Changes: "stored"}).deadLetterChanges() {
        t.Fatal("expected the stored change-set when the recorder kept no other")
    }
}
