package encrypt

import (
    "fmt"
    "regexp"
    "sort"

    "github.com/precision-soft/melody/v4/exception"
)

var keyIdPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

/* KeyProvider hands the cipher its keys; its obligations are in the README. */
type KeyProvider interface {
    CurrentKeyId() string

    ActiveKeyIds() []string

    Key(keyId string) ([]byte, error)
}

/* KeyRing is the set of keys a static provider resolves, judged when the provider is built; see the README. */
type KeyRing struct {
    CurrentKeyId string
    Keys         map[string][]byte
}

/* NewStaticKeyProvider holds a copy of the ring's keys for the life of the process; a ring outside the rules KeyRing names panics naming the field. */
func NewStaticKeyProvider(ring KeyRing) *StaticKeyProvider {
    currentKeyId := ring.CurrentKeyId
    keysById := ring.Keys

    if "" == currentKeyId {
        exception.Panic(exception.NewError("current key id is empty", map[string]any{"field": "KeyRing.CurrentKeyId"}, nil))
    }

    if _, exists := keysById[currentKeyId]; false == exists {
        exception.Panic(exception.NewError("current key id has no key", map[string]any{"field": "KeyRing.CurrentKeyId", "keyId": currentKeyId}, nil))
    }

    copied := make(map[string][]byte, len(keysById))
    for keyId, key := range keysById {
        if false == keyIdPattern.MatchString(keyId) {
            exception.Panic(exception.NewError("key id must match "+keyIdPattern.String(), map[string]any{"field": "KeyRing.Keys", "keyId": keyId}, nil))
        }

        if aes256KeyLength != len(key) {
            exception.Panic(exception.NewError(ErrEncryptionKeyLengthInvalid.Error(), map[string]any{"field": "KeyRing.Keys", "keyId": keyId, "length": len(key)}, ErrEncryptionKeyLengthInvalid))
        }

        if true == isAllZeroKey(key) {
            exception.Panic(exception.NewError("encryption key is all zero bytes; generate the key from crypto/rand", map[string]any{"field": "KeyRing.Keys", "keyId": keyId}, nil))
        }

        copied[keyId] = append([]byte{}, key...)
    }

    return &StaticKeyProvider{
        currentKeyId: currentKeyId,
        keysById:     copied,
    }
}

func isAllZeroKey(key []byte) bool {
    for _, keyByte := range key {
        if 0 != keyByte {
            return false
        }
    }

    return true
}

type StaticKeyProvider struct {
    currentKeyId string
    keysById     map[string][]byte
}

/* String keeps the master keys out of every rendering fmt routes through this value's methods, naming only the current key id. A provider held in an unexported field of another struct is walked by reflection with no method called, so it is not embedded that way. */
func (instance StaticKeyProvider) String() string {
    return "encrypt.StaticKeyProvider{currentKeyId:" + instance.currentKeyId + ", keysById:[redacted]}"
}

/* Format answers every verb that reaches it, the numeric ones included, with the String rendering, so no verb walks the keys by reflection. %p and %w never reach it: fmt prints the operand by reflection before consulting any method. */
func (instance StaticKeyProvider) Format(state fmt.State, verb rune) {
    _, _ = state.Write([]byte(instance.String()))
}

func (instance *StaticKeyProvider) CurrentKeyId() string {
    return instance.currentKeyId
}

func (instance *StaticKeyProvider) ActiveKeyIds() []string {
    others := make([]string, 0, len(instance.keysById))
    for keyId := range instance.keysById {
        if keyId != instance.currentKeyId {
            others = append(others, keyId)
        }
    }

    sort.Strings(others)

    return append([]string{instance.currentKeyId}, others...)
}

func (instance *StaticKeyProvider) Key(keyId string) ([]byte, error) {
    key, exists := instance.keysById[keyId]
    if false == exists {
        return nil, exception.NewError("encryption key not found", map[string]any{"keyId": keyId}, nil)
    }

    return append([]byte{}, key...), nil
}

var _ KeyProvider = (*StaticKeyProvider)(nil)

var _ fmt.Formatter = StaticKeyProvider{}
