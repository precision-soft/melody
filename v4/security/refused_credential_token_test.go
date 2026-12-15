package security

import (
    "testing"

    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type credentialNotRefusedToken struct {
    AnonymousToken
}

func (instance *credentialNotRefusedToken) CredentialRefused() bool {
    return false
}

func TestIsCredentialRefused_AnswersForTheRefusedTokenOnly(t *testing.T) {
    var typedNil *RefusedCredentialToken

    for name, testCase := range map[string]struct {
        token    securitycontract.Token
        expected bool
    }{
        "the refused token":       {NewRefusedCredentialToken(), true},
        "the anonymous token":     {NewAnonymousToken(), false},
        "a nil token":             {nil, false},
        "a typed-nil token":       {typedNil, false},
        "a token answering false": {&credentialNotRefusedToken{}, false},
    } {
        if testCase.expected != IsCredentialRefused(testCase.token) {
            t.Fatalf("%s: expected %v", name, testCase.expected)
        }
    }
}

func TestInvalidTokenChallenge_AddsTheErrorToOneBearerChallengeWithoutAnErrorOnly(t *testing.T) {
    for challenge, expected := range map[string]string{
        "Bearer":                            `Bearer error="invalid_token"`,
        "bearer":                            `bearer error="invalid_token"`,
        "Bearer ":                           `Bearer error="invalid_token"`,
        "Bearer  ":                          `Bearer error="invalid_token"`,
        `Bearer realm="api"`:                `Bearer realm="api", error="invalid_token"`,
        `Basic realm="admin"`:               `Basic realm="admin"`,
        `BearerExtension realm="api"`:       `BearerExtension realm="api"`,
        `Bearer realm="a,b", scope="x"`:     `Bearer realm="a,b", scope="x", error="invalid_token"`,
        `Bearer realm=api`:                  `Bearer realm=api, error="invalid_token"`,
        `Bearer realm="a", Basic realm="b"`: `Bearer realm="a", Basic realm="b"`,
        `Basic realm="b", Bearer`:           `Basic realm="b", Bearer`,
        `Bearer error="invalid_request"`:    `Bearer error="invalid_request"`,
        `Bearer realm="a", ERROR="x"`:       `Bearer realm="a", ERROR="x"`,
        `Bearer realm="unterminated`:        `Bearer realm="unterminated`,
        `Bearer abc==`:                      `Bearer abc==`,
        `Bearer realm="a\"b"`:               `Bearer realm="a\"b", error="invalid_token"`,
        `Bearer realm="a\",b"`:              `Bearer realm="a\",b", error="invalid_token"`,
        `Bearer realm="a", `:                `Bearer realm="a", error="invalid_token"`,
        `Bearer realm="a"b"`:                `Bearer realm="a"b"`,
        `Bearer realm="a"b"c"`:              `Bearer realm="a"b"c"`,
        `Bearer realm="a\"`:                 `Bearer realm="a\"`,
    } {
        if actual := invalidTokenChallenge(challenge); expected != actual {
            t.Fatalf("%q: expected %q, got %q", challenge, expected, actual)
        }
    }
}
