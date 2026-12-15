package encrypttest

import (
    "testing"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
)

func TestNewFakeCipher_AnswersAnIdentityCipherKeptApartFromAnother(t *testing.T) {
    cipher := NewFakeCipher()

    sealed, encryptErr := cipher.Encrypt("plain", encrypt.EncryptOptions{})
    if nil != encryptErr || "plain" != sealed {
        t.Fatalf("expected the identity seal, got %q, %v", sealed, encryptErr)
    }

    opened, decryptErr := cipher.Decrypt(sealed)
    if nil != decryptErr || "plain" != opened {
        t.Fatalf("expected the identity open, got %q, %v", opened, decryptErr)
    }

    if cipher == NewFakeCipher() {
        t.Fatal("expected two fakes to compare apart")
    }
}
