package validation

import (
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func TestRefuseUnreadParameters_NamesTheFirstUnreadParameterInNameOrder(t *testing.T) {
    if refusal := refuseUnreadParameters(ConstraintMinLength, map[string]string{"value": "3"}, []string{"value"}); nil != refusal {
        t.Fatalf("expected the parameters the constraint reads admitted, got %v", refusal)
    }

    refusal := refuseUnreadParameters(ConstraintMinLength, map[string]string{"value": "3", "max": "9", "flags": "i"}, []string{"value"})

    refusalError, isRefusal := refusal.(*exception.Error)
    if false == isRefusal || "flags" != refusalError.Context()["parameter"] || ConstraintMinLength != refusalError.Context()["constraint"] {
        t.Fatalf("expected the refusal to name the constraint and the first unread parameter, got %v", refusal)
    }
}
