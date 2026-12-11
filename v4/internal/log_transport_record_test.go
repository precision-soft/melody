package internal

import (
    "testing"
)

func TestLogTransportRecord_CountsWhatIsRecordedAndForgotten(t *testing.T) {
    before := LogTransportsBuilt()

    RecordLogTransportBuilt()
    if before+1 != LogTransportsBuilt() {
        t.Fatalf("expected one more transport recorded, got %d after %d", LogTransportsBuilt(), before)
    }

    ForgetLogTransportBuilt()
    if before != LogTransportsBuilt() {
        t.Fatalf("expected the count back to %d, got %d", before, LogTransportsBuilt())
    }
}
