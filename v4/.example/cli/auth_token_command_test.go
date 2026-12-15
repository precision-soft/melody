package cli

import (
    "bytes"
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/base64"
    "encoding/json"
    "errors"
    "strings"
    "testing"

    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    authTokenTestSecret         = "auth-token-command-test-secret-padded-to-the-hs256-minimum"
    authTokenTestPreviousSecret = "auth-token-command-test-previous-secret-padded-to-the-minimum"
)

func authTokenTestKeys() []melodysecuritycontract.JwtKey {
    return []melodysecuritycontract.JwtKey{
        {KeyId: "test-2", Algorithm: melodysecurity.JwtAlgorithmHs256, Secret: []byte(authTokenTestSecret)},
        {KeyId: "test-1", Algorithm: melodysecurity.JwtAlgorithmHs256, Secret: []byte(authTokenTestPreviousSecret)},
    }
}

func newAuthTokenTestCommand() *AuthenticationTokenCommand {
    return NewAuthenticationTokenCommand(authTokenTestKeys(), "test-2", 64)
}

func TestAuthenticationTokenCommandPrintsTheTokenOnTheCommandWriter(t *testing.T) {
    secret := []byte(authTokenTestSecret)
    captured := &bytes.Buffer{}

    runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(map[string]string{"user": "alice"}, captured))
    if nil != runErr {
        t.Fatalf("expected the token to be minted, got %v", runErr)
    }

    output := captured.String()
    if false == strings.HasSuffix(output, "\n") || 1 != strings.Count(output, "\n") {
        t.Fatalf("expected exactly one line on the command writer, got %q", output)
    }

    parts := strings.Split(strings.TrimSuffix(output, "\n"), ".")
    if 3 != len(parts) {
        t.Fatalf("expected the line to be a token and nothing else, got %q", output)
    }

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(parts[0] + "." + parts[1]))
    if base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) != parts[2] {
        t.Fatalf("expected the printed token to carry the command's signature, got %q", output)
    }

    payloadJson, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        t.Fatalf("decode the payload: %v", decodeErr)
    }

    claims := map[string]any{}
    if unmarshalErr := json.Unmarshal(payloadJson, &claims); nil != unmarshalErr {
        t.Fatalf("read the claims: %v", unmarshalErr)
    }

    if "alice" != claims["sub"] {
        t.Fatalf("expected the subject alice, got %v", claims["sub"])
    }
}

func TestAuthenticationTokenCommandAnswersARefusedWrite(t *testing.T) {
    refusal := errors.New("broken pipe")

    runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(nil, &refusingWriter{refusal: refusal}))
    if false == errors.Is(runErr, refusal) {
        t.Fatalf("expected the refused write to fail the command, got %v", runErr)
    }
}

func mintedClaims(t *testing.T, contextValues parsedContextValues) map[string]any {
    t.Helper()

    captured := &bytes.Buffer{}
    contextValues.WriterValue = captured
    if runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), contextValues.parse()); nil != runErr {
        t.Fatalf("expected the token to be minted, got %v", runErr)
    }

    parts := strings.Split(strings.TrimSpace(captured.String()), ".")
    payloadJson, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        t.Fatalf("decode the payload: %v", decodeErr)
    }

    claims := map[string]any{}
    if unmarshalErr := json.Unmarshal(payloadJson, &claims); nil != unmarshalErr {
        t.Fatalf("read the claims: %v", unmarshalErr)
    }

    return claims
}

func TestAuthenticationTokenCommandCarriesScopeRolesAloneWithAnEmptyRolesClaim(t *testing.T) {
    claims := mintedClaims(t, parsedContextValues{
        StringSliceValues: map[string][]string{"scope-role": {"ROLE_EDITOR"}},
    })

    roles, isList := claims["roles"].([]any)
    if false == isList || 0 != len(roles) {
        t.Fatalf("expected an empty roles claim beside the scope roles, got %v", claims["roles"])
    }

    scope, isMap := claims["scope"].(map[string]any)
    if false == isMap {
        t.Fatalf("expected a scope claim, got %v", claims["scope"])
    }

    scopeRoles, isScopeList := scope["roles"].([]any)
    if false == isScopeList || 1 != len(scopeRoles) || "ROLE_EDITOR" != scopeRoles[0] {
        t.Fatalf("expected scope.roles [ROLE_EDITOR], got %v", scope["roles"])
    }
}

func TestAuthenticationTokenCommandKeepsTheDefaultRoleAndNoScopeWithoutEitherFlag(t *testing.T) {
    claims := mintedClaims(t, parsedContextValues{})

    roles, isList := claims["roles"].([]any)
    if false == isList || 1 != len(roles) || "ROLE_USER" != roles[0] {
        t.Fatalf("expected the default roles [ROLE_USER], got %v", claims["roles"])
    }

    if _, hasScope := claims["scope"]; true == hasScope {
        t.Fatalf("expected no scope claim, got %v", claims["scope"])
    }
}

func TestAuthenticationTokenCommand_IntegerFlagsParseInBaseTen(t *testing.T) {
    for _, flagName := range []string{"ttl"} {
        for spelling, expected := range map[string]int{"010": 10, "08": 8} {
            observed := -1

            engineCommand := &melodyclicontract.CommandContext{
                Name:  "probe",
                Flags: (&AuthenticationTokenCommand{}).Flags(),
                ExitErrHandler: func(context.Context, *melodyclicontract.CommandContext, error) {
                },
                Action: func(_ context.Context, actionCommand *melodyclicontract.CommandContext) error {
                    observed = actionCommand.Int(flagName)

                    return nil
                },
            }

            if runErr := engineCommand.Run(context.Background(), []string{"probe", "--" + flagName + "=" + spelling}); nil != runErr {
                t.Fatalf("expected --%s=%s to parse, got %v", flagName, spelling, runErr)
            }

            if expected != observed {
                t.Fatalf("expected --%s=%s to read as %d, got %d", flagName, spelling, expected, observed)
            }
        }
    }
}

func TestAuthenticationTokenCommand_SignsUnderTheCurrentKeyAndAKeyIdItIsGiven(t *testing.T) {
    validator := melodysecurity.NewJwtTokenValidator(
        melodysecurity.NewJwtKeyRing(melodysecurity.JwtKeyRingConfig{Keys: authTokenTestKeys(), CurrentKeyId: "test-2"}),
        melodysecurity.JwtTokenValidatorConfig{},
    )

    for keyId, expectedKeyId := range map[string]string{"": "test-2", "test-1": "test-1"} {
        captured := &bytes.Buffer{}
        if runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(map[string]string{"key-id": keyId}, captured)); nil != runErr {
            t.Fatalf("%q: expected the token minted, got %v", keyId, runErr)
        }

        tokenString := strings.TrimSpace(captured.String())
        headerJson, _ := base64.RawURLEncoding.DecodeString(strings.Split(tokenString, ".")[0])
        header := map[string]any{}
        _ = json.Unmarshal(headerJson, &header)
        if expectedKeyId != header["kid"] {
            t.Fatalf("%q: expected the token under %s, got %v", keyId, expectedKeyId, header)
        }

        if _, validateErr := validator.Validate(exampleTestRuntime(), tokenString); nil != validateErr {
            t.Fatalf("%q: expected the token firewall's keys to verify it, got %v", keyId, validateErr)
        }
    }

    runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(map[string]string{"key-id": "test-0"}, &bytes.Buffer{}))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the key id is not one the token firewall holds") {
        t.Fatalf("expected a key id the firewall does not hold refused, got %v", runErr)
    }
}

func TestAuthenticationTokenCommand_RefusesTheProcessesOwnTokenStore(t *testing.T) {
    captured := &bytes.Buffer{}
    runtimeInstance := exampleTestRuntimeOver(context.Background(), melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}))

    runErr := newAuthTokenTestCommand().Run(runtimeInstance, newStringFlagContext(map[string]string{"user": "alice"}, captured))
    if false == errors.Is(runErr, ErrAuthTokenStoreProcessLocal) || false == strings.Contains(runErr.Error(), "configure redis") {
        t.Fatalf("expected the mint refused over the process's own store, got %v", runErr)
    }

    if 0 != captured.Len() {
        t.Fatalf("expected no token printed, got %q", captured.String())
    }
}

func TestAuthenticationTokenCommand_RefusesAPaddedUserAndADeviceRevokeDeviceWouldRefuse(t *testing.T) {
    for name, flags := range map[string]map[string]string{
        "padded user":           {"user": "user-2 "},
        "user with a tab":       {"user": "user\t2"},
        "device with a space":   {"user": "alice", "device": "kitchen tablet"},
        "device past the bound": {"user": "alice", "device": strings.Repeat("d", 65)},
    } {
        captured := &bytes.Buffer{}
        if runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(flags, captured)); nil == runErr || 0 != captured.Len() {
            t.Fatalf("%s: expected the mint refused with nothing printed, got %v and %q", name, runErr, captured.String())
        }
    }

    captured := &bytes.Buffer{}
    if runErr := newAuthTokenTestCommand().Run(exampleTestRuntime(), newStringFlagContext(map[string]string{"user": "alice", "device": strings.Repeat("d", 64)}, captured)); nil != runErr {
        t.Fatalf("expected a device at the bound minted, got %v", runErr)
    }
}
