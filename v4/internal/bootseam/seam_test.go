package bootseam

import (
    "strings"
    "testing"
)

func TestToken_MustBeValidRefusesTheZeroTokenNamingTheDoor(t *testing.T) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatal("expected the zero token to be refused")
        }

        if false == strings.Contains(strings.ToLower(recoveredValue.(error).Error()), "boot only") {
            t.Fatalf("unexpected refusal: %v", recoveredValue)
        }
    }()

    Token{}.MustBeValid("http.RegisterKernelHttpProfilerListener")
}

func TestToken_MustBeValidAdmitsABuiltToken(t *testing.T) {
    NewToken().MustBeValid("http.RegisterKernelHttpProfilerListener")
}
