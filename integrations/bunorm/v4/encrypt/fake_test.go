package encrypt

import (
    "testing"
)

func TestFakeCipher_IsIdentity(t *testing.T) {
    cipher := NewFakeCipher()

    encoded, _ := cipher.Encrypt("value", EncryptOptions{})
    if "value" != encoded {
        t.Fatalf("fake cipher must not transform the value")
    }

    decrypted, _ := cipher.Decrypt(encoded)
    if "value" != decrypted {
        t.Fatalf("fake cipher round-trip mismatch")
    }
}

func TestFakeCipher_ServesABoundColumnAsIdentity(t *testing.T) {
    installCipher(t, crmCipherReference{}.CipherName(), NewFakeCipher())
    installSealBinding(t, crmIbanBinding{}, true)

    stored, valueErr := EncryptedStringFor[crmIbanBinding]("value").Value()
    if nil != valueErr || "value" != string(stored.([]byte)) {
        t.Fatalf("expected the fake to store the plaintext, got %q (%v)", stored, valueErr)
    }

    var scanned EncryptedStringFor[crmIbanBinding]
    if scanErr := scanned.Scan(stored); nil != scanErr || "value" != string(scanned) {
        t.Fatalf("expected the fake to read it back, got %q (%v)", string(scanned), scanErr)
    }

    if candidates, candidatesErr := CiphertextCandidatesFor[crmIbanBinding]("value"); nil != candidatesErr || 1 != len(candidates) || "value" != string(candidates[0]) {
        t.Fatalf("expected the identity candidate, got %q (%v)", candidates, candidatesErr)
    }
}

func TestIsFakeCipher_SeesAFakeBehindADecorator(t *testing.T) {
    fake := NewFakeCipher()

    for _, currentCase := range []struct {
        name     string
        cipher   Cipher
        expected bool
    }{
        {"the fake itself", fake, true},
        {"one decorator", &unwrappingCipher{inner: fake}, true},
        {"two decorators", &unwrappingCipher{inner: &unwrappingCipher{inner: fake}}, true},
        {"a decorator over nothing", &unwrappingCipher{inner: nil}, false},
        {"a real cipher behind a decorator", &unwrappingCipher{inner: newCrmCipher(t)}, false},
    } {
        if currentCase.expected != isFakeCipher(currentCase.cipher) {
            t.Fatalf("%s: expected %v", currentCase.name, currentCase.expected)
        }
    }
}
