package totp

import (
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/exception"
)

/* rfc6238Secret is the ASCII secret "12345678901234567890" encoded as base32, from the RFC 6238 test vectors. */
const rfc6238Secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestVerify_Rfc6238KnownAnswer(t *testing.T) {
    /* the RFC's SHA-1 8-digit code at T=59 is 94287082; truncated to 6 digits it is 287082 */
    ok, verifyErr := Verify(rfc6238Secret, "287082", Options{Clock: clock.NewFrozenClock(time.Unix(59, 0))})
    if nil != verifyErr {
        t.Fatalf("verify: %v", verifyErr)
    }

    if false == ok {
        t.Fatal("expected the RFC 6238 known-answer code to verify")
    }
}

func TestGenerateAndVerifyRoundTrip(t *testing.T) {
    secret, secretErr := GenerateSecret()
    if nil != secretErr {
        t.Fatalf("generate secret: %v", secretErr)
    }

    now := time.Now()

    code, codeErr := GenerateCodeAt(secret, now, Options{})
    if nil != codeErr {
        t.Fatalf("generate code: %v", codeErr)
    }

    ok, verifyErr := Verify(secret, code, Options{Clock: clock.NewFrozenClock(now)})
    if nil != verifyErr || false == ok {
        t.Fatalf("expected a freshly generated code to verify, ok=%v err=%v", ok, verifyErr)
    }
}

func TestVerify_AcceptsCodeWithinSkew(t *testing.T) {
    secret, _ := GenerateSecret()
    now := time.Unix(1_700_000_000, 0)

    previous, _ := GenerateCodeAt(secret, now.Add(-30*time.Second), Options{})

    ok, _ := Verify(secret, previous, Options{Clock: clock.NewFrozenClock(now)})
    if false == ok {
        t.Fatal("expected a previous-step code to verify within skew")
    }
}

/* two steps is the first offset the one-step window must refuse; three would hide a Skew+1 bound */
func TestVerify_RejectsCodeOutsideSkew(t *testing.T) {
    secret, _ := GenerateSecret()
    now := time.Unix(1_700_000_000, 0)

    stale, _ := GenerateCodeAt(secret, now.Add(-60*time.Second), Options{})

    ok, _ := Verify(secret, stale, Options{Clock: clock.NewFrozenClock(now)})
    if true == ok {
        t.Fatal("expected a code two steps old — the first offset outside the default window — to be rejected")
    }

    ahead, _ := GenerateCodeAt(secret, now.Add(60*time.Second), Options{})

    okAhead, _ := Verify(secret, ahead, Options{Clock: clock.NewFrozenClock(now)})
    if true == okAhead {
        t.Fatal("expected a code two steps ahead to be rejected as well")
    }
}

func TestVerify_RejectsWrongCode(t *testing.T) {
    secret, _ := GenerateSecret()

    ok, _ := Verify(secret, "000000", Options{Clock: clock.NewFrozenClock(time.Unix(59, 0))})
    if true == ok {
        /* astronomically unlikely to be the real code; guards against an always-true bug */
        t.Fatal("expected an arbitrary code to be rejected")
    }
}

func TestOtpauthUri_ContainsSecretAndIssuer(t *testing.T) {
    uri, uriErr := OtpauthUri("Melody", "alice@example.com", rfc6238Secret, Options{})
    if nil != uriErr {
        t.Fatalf("otpauth uri: %v", uriErr)
    }

    if false == containsAll(uri, "otpauth://totp/", "secret="+rfc6238Secret, "issuer=Melody", "period=30", "digits=6") {
        t.Fatalf("unexpected otpauth uri: %s", uri)
    }
}

func TestGenerateRecoveryCodes_UniqueAndFormatted(t *testing.T) {
    codes, codesErr := GenerateRecoveryCodes(8)
    if nil != codesErr {
        t.Fatalf("recovery codes: %v", codesErr)
    }

    if 8 != len(codes) {
        t.Fatalf("expected 8 recovery codes, got %d", len(codes))
    }

    seen := map[string]bool{}
    for _, code := range codes {
        if true == seen[code] {
            t.Fatalf("duplicate recovery code %q", code)
        }
        seen[code] = true

        if 11 != len(code) || '-' != code[5] {
            t.Fatalf("unexpected recovery code format %q", code)
        }
    }
}

func TestGenerateRecoveryCodes_ACountAtOrBelowZeroYieldsTheDefaultSetSize(t *testing.T) {
    for _, count := range []int{0, -1} {
        codes, codesErr := GenerateRecoveryCodes(count)
        if nil != codesErr || defaultRecoveryCount != len(codes) {
            t.Fatalf("count %d: expected %d recovery codes, got %d, %v", count, defaultRecoveryCount, len(codes), codesErr)
        }
    }
}

func TestVerify_BeforeTheUnixEpochNoStepVerifies(t *testing.T) {
    key, _ := decodeSecret(rfc6238Secret, 0)
    before := time.Unix(-150, 0)
    negativeStep := int64(-150 / 30)

    for delta := int64(-1); delta <= 1; delta++ {
        wrapped := hotpCode(key, uint64(negativeStep+delta), 6)

        if ok, verifyErr := Verify(rfc6238Secret, wrapped, Options{Clock: clock.NewFrozenClock(before)}); true == ok || nil != verifyErr {
            t.Fatalf("expected the code of a wrapped negative step refused, got %v %v", ok, verifyErr)
        }
    }

    if _, codeErr := GenerateCodeAt(rfc6238Secret, before, Options{}); nil == codeErr || "totp time is before the unix epoch" != exception.FromError(codeErr).Message() {
        t.Fatalf("expected an instant before the epoch refused, got %v", codeErr)
    }
}

func TestVerifyAndGenerateCodeAt_RefuseAnEmptySecret(t *testing.T) {
    for _, secret := range []string{"", " - ="} {
        if _, verifyErr := Verify(secret, "123456", Options{}); nil == verifyErr || "totp secret is empty" != exception.FromError(verifyErr).Message() {
            t.Fatalf("%q: expected the empty secret refused by Verify, got %v", secret, verifyErr)
        }

        if _, codeErr := GenerateCodeAt(secret, time.Now(), Options{}); nil == codeErr || "totp secret is empty" != exception.FromError(codeErr).Message() {
            t.Fatalf("%q: expected the empty secret refused by GenerateCodeAt, got %v", secret, codeErr)
        }
    }
}

func TestOtpauthUri_RendersTheResolvedPeriodInSeconds(t *testing.T) {
    uri, uriErr := OtpauthUri("Melody", "alice@example.com", rfc6238Secret, Options{Period: bound.Of(90 * time.Second), Digits: bound.Of(8)})
    if nil != uriErr {
        t.Fatalf("otpauth uri: %v", uriErr)
    }

    if false == containsAll(uri, "period=90&", "digits=8&") {
        t.Fatalf("unexpected otpauth uri: %s", uri)
    }
}

func TestOtpauthUri_AnswersRefusedOptionsAsTheError(t *testing.T) {
    _, uriErr := OtpauthUri("Melody", "alice@example.com", rfc6238Secret, Options{Digits: bound.Of(9)})
    expectRefusalNamingField(t, uriErr, "totp.Options.Digits")
}

func TestResolve_TheZeroValueIsTheInteroperableDefault(t *testing.T) {
    resolved, resolveErr := Options{}.Resolve()
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if 30*time.Second != resolved.Period || 6 != resolved.Digits || 1 != resolved.Skew || 16 != resolved.MinimumSecretBytes || nil == resolved.Clock {
        t.Fatalf("expected 30s / 6 / 1 / 16 / the system clock, got %+v", resolved)
    }
}

func TestResolve_AValueInsideItsRangeIsKept(t *testing.T) {
    resolved, resolveErr := Options{Period: bound.Of(90 * time.Second), Digits: bound.Of(8), Skew: bound.Of(10)}.Resolve()
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if 90*time.Second != resolved.Period || 8 != resolved.Digits || 10 != resolved.Skew {
        t.Fatalf("expected 90s / 8 / 10, got %+v", resolved)
    }
}

func TestResolve_AValueOutsideItsRangeIsRefusedNamingTheField(t *testing.T) {
    for field, config := range map[string]Options{
        "totp.Options.Period":             {Period: bound.Of(25 * time.Hour)},
        "totp.Options.Digits":             {Digits: bound.Of(9)},
        "totp.Options.Skew":               {Skew: bound.Of(11)},
        "totp.Options.MinimumSecretBytes": {MinimumSecretBytes: bound.Of(65)},
    } {
        _, resolveErr := config.Resolve()
        expectRefusalNamingField(t, resolveErr, field)
    }

    for field, config := range map[string]Options{
        "totp.Options.Period":             {Period: bound.Of(time.Duration(0))},
        "totp.Options.Digits":             {Digits: bound.Of(5)},
        "totp.Options.Skew":               {Skew: bound.Of(-1)},
        "totp.Options.MinimumSecretBytes": {MinimumSecretBytes: bound.Of(0)},
    } {
        _, resolveErr := config.Resolve()
        expectRefusalNamingField(t, resolveErr, field)
    }
}

func TestResolve_UnlimitedIsRefusedOnEveryField(t *testing.T) {
    for field, config := range map[string]Options{
        "totp.Options.Period":             {Period: bound.UnlimitedDuration()},
        "totp.Options.Digits":             {Digits: bound.UnlimitedCount()},
        "totp.Options.Skew":               {Skew: bound.UnlimitedCount()},
        "totp.Options.MinimumSecretBytes": {MinimumSecretBytes: bound.UnlimitedCount()},
    } {
        _, resolveErr := config.Resolve()
        expectRefusalNamingField(t, resolveErr, field)
    }
}

func TestResolve_APeriodOfAFractionOfASecondIsRefused(t *testing.T) {
    _, resolveErr := Options{Period: bound.Of(1500 * time.Millisecond)}.Resolve()
    expectRefusalNamingField(t, resolveErr, "totp.Options.Period")
}

func TestVerify_ANonDefaultPeriodStepsTheCounterByItsSeconds(t *testing.T) {
    for period, at := range map[time.Duration]int64{
        time.Second:      1,
        60 * time.Second: 118,
        24 * time.Hour:   86400,
    } {
        config := Options{Period: bound.Of(period), Skew: bound.Of(0), Clock: clock.NewFrozenClock(time.Unix(at, 0))}

        code, codeErr := GenerateCodeAt(rfc6238Secret, time.Unix(at, 0), config)
        if nil != codeErr || "287082" != code {
            t.Fatalf("expected the known answer for a %v period at T=%d, got %q (%v)", period, at, code, codeErr)
        }

        ok, verifyErr := Verify(rfc6238Secret, "287082", config)
        if nil != verifyErr || false == ok {
            t.Fatalf("expected the known answer to verify for a %v period at T=%d, ok=%v err=%v", period, at, ok, verifyErr)
        }
    }
}

func TestVerify_ASkewOfZeroAcceptsTheCurrentStepAlone(t *testing.T) {
    secret, _ := GenerateSecret()
    now := time.Unix(1_700_000_010, 0)

    current, _ := GenerateCodeAt(secret, now, Options{})
    previous, _ := GenerateCodeAt(secret, now.Add(-30*time.Second), Options{})

    ok, verifyErr := Verify(secret, current, Options{Skew: bound.Of(0), Clock: clock.NewFrozenClock(now)})
    if nil != verifyErr || false == ok {
        t.Fatalf("expected the current step to verify under a zero skew, ok=%v err=%v", ok, verifyErr)
    }

    ok, verifyErr = Verify(secret, previous, Options{Skew: bound.Of(0), Clock: clock.NewFrozenClock(now)})
    if nil != verifyErr || true == ok {
        t.Fatalf("expected the previous step to be refused under a zero skew, ok=%v err=%v", ok, verifyErr)
    }
}

func TestVerify_AnswersRefusedOptionsAsTheError(t *testing.T) {
    _, verifyErr := Verify(rfc6238Secret, "287082", Options{Skew: bound.Of(11)})
    expectRefusalNamingField(t, verifyErr, "totp.Options.Skew")
}

func TestGenerateCodeAt_AnswersRefusedOptionsAsTheError(t *testing.T) {
    _, codeErr := GenerateCodeAt(rfc6238Secret, time.Unix(59, 0), Options{Period: bound.Of(25 * time.Hour)})
    expectRefusalNamingField(t, codeErr, "totp.Options.Period")
}

func TestVerify_ANilClockReadsTheSystemClock(t *testing.T) {
    secret, _ := GenerateSecret()

    code, _ := GenerateCodeAt(secret, time.Now(), Options{})

    ok, verifyErr := Verify(secret, code, Options{})
    if nil != verifyErr || false == ok {
        t.Fatalf("expected a code for now to verify on the system clock, ok=%v err=%v", ok, verifyErr)
    }
}

func containsAll(haystack string, needles ...string) bool {
    for _, needle := range needles {
        found := false
        for index := 0; index+len(needle) <= len(haystack); index++ {
            if haystack[index:index+len(needle)] == needle {
                found = true

                break
            }
        }
        if false == found {
            return false
        }
    }

    return true
}

func TestVerify_ToleratesWhitespaceInTheSubmittedCode(t *testing.T) {
    at := time.Unix(1111111109, 0)

    code, codeErr := GenerateCodeAt(rfc6238Secret, at, Options{})
    if nil != codeErr {
        t.Fatalf("unexpected code error: %v", codeErr)
    }

    variants := []string{
        " " + code + " ",
        code[:3] + " " + code[3:],
        code[:3] + " " + code[3:],
        "\t" + code,
    }

    for _, variant := range variants {
        valid, verifyErr := Verify(rfc6238Secret, variant, Options{Clock: clock.NewFrozenClock(at)})
        if nil != verifyErr {
            t.Fatalf("unexpected verify error for %q: %v", variant, verifyErr)
        }

        if false == valid {
            t.Fatalf("expected the whitespace variant %q to verify", variant)
        }
    }
}

func TestVerify_StillRejectsWrongAndShortCodes(t *testing.T) {
    at := time.Unix(1111111109, 0)

    code, codeErr := GenerateCodeAt(rfc6238Secret, at, Options{})
    if nil != codeErr {
        t.Fatalf("unexpected code error: %v", codeErr)
    }

    flipped := code[:5] + string('0'+(code[5]-'0'+1)%10)

    for _, invalid := range []string{"12 34", "  ", flipped[:3] + " " + flipped[3:]} {
        valid, verifyErr := Verify(rfc6238Secret, invalid, Options{Clock: clock.NewFrozenClock(at)})
        if nil != verifyErr {
            t.Fatalf("unexpected verify error for %q: %v", invalid, verifyErr)
        }

        if true == valid {
            t.Fatalf("expected %q to be rejected", invalid)
        }
    }
}

func TestNormalizeCode_StripsEveryWhitespaceForm(t *testing.T) {
    /* the last variant carries a real non-breaking space (U+00A0), the separator a mobile copy/paste of a displayed code keeps */
    for _, variant := range []string{"123456", "123 456", " 123456 ", "1 2 3 4 5 6", "123\t456", "123 456"} {
        if normalized := NormalizeCode(variant); "123456" != normalized {
            t.Fatalf("expected %q to normalize to \"123456\", got %q", variant, normalized)
        }
    }
}

func expectRefusalNamingField(t *testing.T, err error, field string) {
    t.Helper()

    var refusal *exception.Error
    if false == errors.As(err, &refusal) {
        t.Fatalf("expected a refusal naming %s, got %v", field, err)
    }

    if field != refusal.Context()["field"] {
        t.Fatalf("expected the refusal to name %s, got %+v", field, refusal.Context())
    }
}

func TestOtpauthUri_WritesASpaceInTheIssuerAsPercentTwenty(t *testing.T) {
    uri, uriErr := OtpauthUri("Acme Corp", "alice@example.com", rfc6238Secret, Options{})
    if nil != uriErr {
        t.Fatalf("otpauth uri: %v", uriErr)
    }

    if false == containsAll(uri, "otpauth://totp/Acme%20Corp:", "issuer=Acme%20Corp") || true == strings.Contains(uri, "+") {
        t.Fatalf("expected the space written as %%20 in the label and the query, got %s", uri)
    }
}

func TestOtpauthUri_RefusesAnIssuerHoldingAColon(t *testing.T) {
    if _, uriErr := OtpauthUri("Acme:Corp", "alice@example.com", rfc6238Secret, Options{}); nil == uriErr {
        t.Fatal("expected an issuer holding a colon refused, since the label splits issuer and account at it")
    }
}

func TestVerifyAndGenerateCodeAt_ASecretShorterThanTheMinimumIsRefusedAndTheDoorAdmitsIt(t *testing.T) {
    const eightyBitSecret = "JBSWY3DPEHPK3PXP"
    instant := time.Unix(1_700_000_000, 0)

    if _, generateErr := GenerateCodeAt(eightyBitSecret, instant, Options{}); nil == generateErr || "totp secret is shorter than the minimum" != generateErr.Error() {
        t.Fatalf("expected the short secret refused by GenerateCodeAt, got %v", generateErr)
    }

    if _, verifyErr := Verify(eightyBitSecret, "000000", Options{Clock: clock.NewFrozenClock(instant)}); nil == verifyErr || "totp secret is shorter than the minimum" != verifyErr.Error() {
        t.Fatalf("expected the short secret refused by Verify, got %v", verifyErr)
    }

    door := Options{MinimumSecretBytes: bound.Of(10), Clock: clock.NewFrozenClock(instant)}
    code, generateErr := GenerateCodeAt(eightyBitSecret, instant, door)
    if nil != generateErr {
        t.Fatalf("expected the door to admit the short secret, got %v", generateErr)
    }

    if verified, verifyErr := Verify(eightyBitSecret, code, door); nil != verifyErr || false == verified {
        t.Fatalf("expected the code verified through the door, got %t %v", verified, verifyErr)
    }
}
