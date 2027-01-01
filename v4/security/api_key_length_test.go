package security

import (
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func apiKeyConstructionRefusal(build func()) map[string]any {
    var context map[string]any

    func() {
        defer func() {
            if recoveredErr, isError := recover().(error); true == isError {
                context = exception.LogContext(recoveredErr, exception.LogContextOptions{})
                context["message"] = recoveredErr.Error()
            }
        }()

        build()
    }()

    return context
}

func TestApiKeyMinimumLength_RefusesAShortKeyAtEitherDoorAndLowersOnlyThroughTheField(t *testing.T) {
    shortKey := strings.Repeat("k", DefaultApiKeyMinimumLength-1)
    exactKey := strings.Repeat("k", DefaultApiKeyMinimumLength)

    fields := map[string]string{
        "NewApiKeyHeaderAuthenticator": "ApiKeyHeaderAuthenticatorConfig.MinimumKeyLength",
        "NewApiKeyHeaderRule":          "ApiKeyHeaderRuleConfig.MinimumKeyLength",
    }

    doors := map[string]func(key string, limit bound.Count){
        "NewApiKeyHeaderAuthenticator": func(key string, limit bound.Count) {
            NewApiKeyHeaderAuthenticator(key, ApiKeyHeaderAuthenticatorConfig{MinimumKeyLength: limit, UserIdentifier: "system"})
        },
        "NewApiKeyHeaderRule": func(key string, limit bound.Count) {
            NewApiKeyHeaderRule(&alwaysApplyingMatcher{}, key, ApiKeyHeaderRuleConfig{MinimumKeyLength: limit})
        },
    }

    for door, build := range doors {
        refusal := apiKeyConstructionRefusal(func() { build(shortKey, bound.Count{}) })
        if nil == refusal || "expectedValue" != refusal["argument"] || door != refusal["door"] || fields[door] != refusal["field"] || false == strings.Contains(fmt.Sprint(refusal["message"]), fields[door]) || DefaultApiKeyMinimumLength-1 != refusal["secretLength"] || DefaultApiKeyMinimumLength != refusal["minimumLength"] {
            t.Fatalf("%s: expected a key one byte short refused naming the argument, the door and both lengths, got %v", door, refusal)
        }

        if true == strings.Contains(fmt.Sprint(refusal), shortKey) {
            t.Fatalf("%s: expected the refusal never to carry the key, got %v", door, refusal)
        }

        for name, admitted := range map[string]func(){
            "a key of the default minimum":            func() { build(exactKey, bound.Count{}) },
            "a short key under a lowered minimum":     func() { build(shortKey, bound.Of(DefaultApiKeyMinimumLength-1)) },
            "a one byte key under the lowest minimum": func() { build("k", bound.Of(1)) },
        } {
            if refusal := apiKeyConstructionRefusal(admitted); nil != refusal {
                t.Fatalf("%s: expected %s admitted, got %v", door, name, refusal)
            }
        }

        if refusal := apiKeyConstructionRefusal(func() { build(exactKey, bound.Of(DefaultApiKeyMinimumLength+1)) }); nil == refusal || DefaultApiKeyMinimumLength+1 != refusal["minimumLength"] {
            t.Fatalf("%s: expected a raised minimum to refuse a key of the default length, got %v", door, refusal)
        }

        for name, limit := range map[string]bound.Count{"zero": bound.Of(0), "unlimited": bound.UnlimitedCount()} {
            refusal := apiKeyConstructionRefusal(func() { build(exactKey, limit) })
            if nil == refusal || false == strings.Contains(fmt.Sprint(refusal), fields[door]) {
                t.Fatalf("%s: expected a %s minimum refused naming the field, got %v", door, name, refusal)
            }
        }
    }
}

func TestDefaultApiKeyMinimumLength_IsTheHmacSecretFloor(t *testing.T) {
    if 32 != DefaultApiKeyMinimumLength {
        t.Fatalf("expected the default api key minimum of 32 bytes, got %d", DefaultApiKeyMinimumLength)
    }
}
