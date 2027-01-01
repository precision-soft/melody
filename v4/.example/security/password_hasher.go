package security

import (
    "errors"
    "fmt"

    melodyexception "github.com/precision-soft/melody/v4/exception"
    "golang.org/x/crypto/bcrypt"
)

const PasswordMaximumBytes = 72

const UsernameMaximumBytes = 255

const PasswordTooLongMessage = "password must not exceed 72 bytes"

const PasswordMinimumBytes = 8

const PasswordTooShortMessage = "password must hold at least 8 bytes"

func HashPassword(plaintextPassword string) (string, error) {
    passwordHash, hashErr := bcrypt.GenerateFromPassword([]byte(plaintextPassword), bcrypt.DefaultCost)
    if nil != hashErr {
        return "", fmt.Errorf("failed to hash password: %w", hashErr)
    }

    return string(passwordHash), nil
}

func MustHashPassword(plaintextPassword string) string {
    passwordHash, hashErr := HashPassword(plaintextPassword)
    if nil != hashErr {
        melodyexception.Panic(melodyexception.FromError(hashErr))
    }

    return passwordHash
}

func PasswordMatches(passwordHash string, plaintextPassword string) bool {
    compareErr := comparePasswordHash([]byte(passwordHash), []byte(plaintextPassword))
    if nil == compareErr {
        return true
    }

    /* a mismatch is the one refusal bcrypt pays for in full; every other one is a stored value it could not use */
    if false == errors.Is(compareErr, bcrypt.ErrMismatchedHashAndPassword) {
        _ = comparePasswordHash([]byte(dummyPasswordHash), []byte(plaintextPassword))
    }

    return false
}

var comparePasswordHash = bcrypt.CompareHashAndPassword

var dummyPasswordHash = MustHashPassword("melody-example-absent-user-timing-equalizer")

/* compared and discarded, so an absent username costs what a wrong password costs */
func DummyPasswordMatch(plaintextPassword string) bool {
    return PasswordMatches(dummyPasswordHash, plaintextPassword)
}
