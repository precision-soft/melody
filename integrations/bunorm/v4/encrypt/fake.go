package encrypt

import (
    "sync/atomic"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt/internal/fakebridge"
    "github.com/precision-soft/melody/v4/exception"
)

var fakeCipherSequenceNumber atomic.Uint64

const (
    fakeCipherConstructorName           = "encrypttest.NewFakeCipher"
    fakeCipherOutsideDevelopmentMessage = "the encrypt module is handed the fake cipher outside the development environment: it would write every encrypted column in clear"
)

func init() {
    fakebridge.NewFakeCipher = func() any {
        return newFakeCipher()
    }

    fakebridge.Install = func(config any) func() {
        moduleConfig := config.(ModuleConfig)
        if nil != moduleConfig.CipherFactory {
            exception.Panic(exception.NewError(
                "encrypttest installs the cipher the test builds; a CipherFactory is called by the boot alone",
                map[string]any{"field": "ModuleConfig.CipherFactory"},
                nil,
            ))
        }

        if true == moduleConfig.BoundDialectsOnly {
            exception.Panic(exception.NewError(
                "encrypttest installs the process-wide tables, which a module under BoundDialectsOnly leaves empty; register the module in the test and open its database over BindDialect",
                map[string]any{"field": "ModuleConfig.BoundDialectsOnly"},
                nil,
            ))
        }

        moduleInstance := NewModule(moduleConfig)
        moduleInstance.validateConfig()

        return swapRegistries(moduleInstance.registries())
    }
}

/* newFakeCipher answers an identity cipher, for tests and local development only; encrypttest.NewFakeCipher is its door. */
func newFakeCipher() Cipher {
    return &fakeCipher{
        instanceNumber: fakeCipherSequenceNumber.Add(1),
    }
}

/* the instance number keeps two fakes apart: a zero-size struct gives every instance the same address, so two fakes would compare equal */
type fakeCipher struct {
    instanceNumber uint64
}

func (instance *fakeCipher) Encrypt(plaintext string, options EncryptOptions) (string, error) {
    return plaintext, nil
}

func (instance *fakeCipher) EncryptDeterministic(plaintext string, options EncryptOptions) (string, error) {
    return plaintext, nil
}

func (instance *fakeCipher) CiphertextCandidates(plaintext string) ([][]byte, error) {
    return [][]byte{[]byte(plaintext)}, nil
}

func (instance *fakeCipher) Decrypt(encoded string) (string, error) {
    return encoded, nil
}

/* the fake carries the binding door as the identity: a bound column over it stores the plaintext and reads back what it holds, and a binding's switch has no format to read */
func (instance *fakeCipher) sealBoundValue(plaintext string, binding sealBinding, deterministic bool) (string, error) {
    return plaintext, nil
}

func (instance *fakeCipher) sealBoundValueWithKeyId(plaintext string, keyId string, binding sealBinding, deterministic bool) (string, error) {
    return plaintext, nil
}

func (instance *fakeCipher) openStored(stored string, binding sealBinding) (openedSeal, error) {
    return openedSeal{plaintext: stored}, nil
}

func (instance *fakeCipher) boundCandidates(plaintext string, binding sealBinding) ([][]byte, error) {
    return [][]byte{[]byte(plaintext)}, nil
}

/* isFakeCipher walks a decorator's Unwrap chain, so a fake behind a decorator is a fake; the walk stops at the chain's depth bound, a malformed chain being refused where the cipher is configured */
func isFakeCipher(cipher Cipher) bool {
    current := cipher

    for links := 0; maxCipherUnwrapDepth >= links; links++ {
        if _, isFake := current.(*fakeCipher); true == isFake {
            return true
        }

        unwrapper, isUnwrapper := current.(CipherUnwrapper)
        if false == isUnwrapper {
            return false
        }

        current = unwrapper.Unwrap()
        if true == exception.IsNil(current) {
            return false
        }
    }

    return false
}

var _ Cipher = (*fakeCipher)(nil)

var _ bindingSealer = (*fakeCipher)(nil)
