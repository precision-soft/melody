package validation

import (
    "testing"

    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

func TestAlpha_PointerToStringInvalidIsRejected(t *testing.T) {
    constraint := &Alpha{}

    validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, pointerOf("abc123"))

    if nil == validationError {
        t.Fatalf("fail-open: non-alpha via *string passed validation")
    }
}

func TestAlpha_NonStringIsRejected(t *testing.T) {
    constraint := &Alpha{}

    validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, 12345)

    if nil == validationError {
        t.Fatalf("fail-open: non-string passed the alpha constraint")
    }
}

func TestAlpha_TheFourExitsTakenBeforeThePatternRuns(t *testing.T) {
    assertCharacterConstraintExits(t, &Alpha{}, "letters", ConstraintAlphaErrorNotAlpha)
}

