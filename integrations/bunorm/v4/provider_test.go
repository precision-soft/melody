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

func TestValidateHost_AdmitsANameAnIpv4AndAnIpv6LiteralAndRefusesAHostCarryingAPort(t *testing.T) {
    for _, host := range []string{"db", "10.0.0.1", "::1", "[::1]", "fe80::1%eth0", "[fe80::1%eth0]", "::ffff:10.0.0.1"} {
        if validateErr := ValidateHost(host); nil != validateErr {
            t.Fatalf("expected %q admitted, got %v", host, validateErr)
        }
    }

    for _, host := range []string{"db:3306", "10.0.0.1:5432", "[::1]:5432", "db:"} {
        if validateErr := ValidateHost(host); false == errors.Is(validateErr, ErrConnectionHostIsInvalid) {
            t.Fatalf("expected %q refused with ErrConnectionHostIsInvalid, got %v", host, validateErr)
        }
    }
}
