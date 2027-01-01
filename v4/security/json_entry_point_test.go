package security

import (
    nethttp "net/http"
    "testing"
)

func TestJsonEntryPoint_ZeroConfigChallengesWithBearer(t *testing.T) {
    entryPoint := NewJsonEntryPoint(JsonEntryPointConfig{})

    response, startErr := entryPoint.Start(testRuntime(), bearerRequest(""))
    if nil != startErr {
        t.Fatalf("unexpected start error: %v", startErr)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a 401 status, got %d", response.StatusCode())
    }

    if "Bearer" != DefaultChallenge || DefaultChallenge != response.Headers().Get("WWW-Authenticate") {
        t.Fatalf("expected a WWW-Authenticate: Bearer header, got %q", response.Headers().Get("WWW-Authenticate"))
    }
}

func TestJsonEntryPoint_WritesTheConfiguredChallenge(t *testing.T) {
    entryPoint := NewJsonEntryPoint(JsonEntryPointConfig{Challenge: `Bearer realm="api"`})

    response, startErr := entryPoint.Start(testRuntime(), bearerRequest(""))
    if nil != startErr {
        t.Fatalf("unexpected start error: %v", startErr)
    }

    if `Bearer realm="api"` != response.Headers().Get("WWW-Authenticate") {
        t.Fatalf("expected the configured challenge, got %q", response.Headers().Get("WWW-Authenticate"))
    }
}

func TestJsonEntryPoint_RefusesAChallengeHoldingALineBreak(t *testing.T) {
    for _, challenge := range []string{"Bearer\r\nSet-Cookie: forged=1", "Bearer\nrealm", "Bearer\x00", "Bearer\u2028"} {
        expectPanicNamingField(t, "JsonEntryPointConfig.Challenge", func() {
            NewJsonEntryPoint(JsonEntryPointConfig{Challenge: challenge})
        })
    }
}

func TestJsonEntryPoint_AnAbsentChallengeIsTheFirewalls(t *testing.T) {
    entryPoint := NewJsonEntryPoint(JsonEntryPointConfig{})

    runtimeInstance := testRuntime()
    SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(NewCompiledFirewall(CompiledFirewallConfig{Name: "main", Matcher: NewPathPrefixMatcher("/"), Challenge: `Basic realm="admin"`}), NewAnonymousToken()))

    response, startErr := entryPoint.Start(runtimeInstance, bearerRequest(""))
    if nil != startErr {
        t.Fatalf("unexpected start error: %v", startErr)
    }

    if `Basic realm="admin"` != response.Headers().Get("WWW-Authenticate") {
        t.Fatalf("expected the firewall's challenge, got %q", response.Headers().Get("WWW-Authenticate"))
    }

    configured, configuredErr := NewJsonEntryPoint(JsonEntryPointConfig{Challenge: "Bearer"}).Start(runtimeInstance, bearerRequest(""))
    if nil != configuredErr || "Bearer" != configured.Headers().Get("WWW-Authenticate") {
        t.Fatalf("expected the entry point's own challenge over the firewall's, got %q", configured.Headers().Get("WWW-Authenticate"))
    }
}

func TestJsonEntryPoint_ARefusedBearerCredentialIsChallengedWithInvalidToken(t *testing.T) {
    for firewallChallenge, expected := range map[string]string{
        "Bearer":              `Bearer error="invalid_token"`,
        `Bearer realm="api"`:  `Bearer realm="api", error="invalid_token"`,
        `Basic realm="admin"`: `Basic realm="admin"`,
    } {
        runtimeInstance := testRuntime()
        SecurityContextSetOnRuntime(runtimeInstance, NewSecurityContext(NewCompiledFirewall(CompiledFirewallConfig{Name: "main", Matcher: NewPathPrefixMatcher("/"), Challenge: firewallChallenge}), NewRefusedCredentialToken()))

        response, startErr := NewJsonEntryPoint(JsonEntryPointConfig{}).Start(runtimeInstance, bearerRequest("refused"))
        if nil != startErr || expected != response.Headers().Get("WWW-Authenticate") {
            t.Fatalf("%q: expected %q, got %q %v", firewallChallenge, expected, response.Headers().Get("WWW-Authenticate"), startErr)
        }
    }
}
