package bunorm

import (
    "errors"
    "testing"
)

func TestValidatePort_AdmitsAnAbsentOrDecimalPortAndRefusesAnyOther(t *testing.T) {
    for _, port := range []string{"", "1", "5432", "65535"} {
        if validateErr := ValidatePort(port); nil != validateErr {
            t.Fatalf("expected %q admitted, got %v", port, validateErr)
        }
    }

    for _, port := range []string{"0", "65536", "-1", "05432", "54 32", "postgres", "+5432"} {
        if validateErr := ValidatePort(port); false == errors.Is(validateErr, ErrConnectionPortIsInvalid) {
            t.Fatalf("expected %q refused with ErrConnectionPortIsInvalid, got %v", port, validateErr)
        }
    }
}
