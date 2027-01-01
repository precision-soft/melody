package encrypt

import (
    "bytes"
    "crypto/aes"
    "crypto/cipher"
    "crypto/hmac"
    "crypto/rand"
    "crypto/sha256"
    "encoding/base64"
    "regexp"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/exception"
)

const (
    encryptionMarker = "<ENC>"
    markerGlue       = "\x00"
    formatGcmV1      = "gcm1"
    formatGcmV2      = "gcm2"

    deterministicNonceLabel = "melody/encrypt/deterministic-nonce/v1"

    boundDeterministicNonceLabel = "melody/encrypt/deterministic-nonce/v2"

    sealBindingDomain = "melody/encrypt/seal-binding"

    minNonceSize = 12

    gcmTagOverhead = 16
)

var markerPrefix = encryptionMarker + markerGlue + formatGcmV1 + markerGlue

var boundMarkerPrefix = encryptionMarker + markerGlue + formatGcmV2 + markerGlue

var markerFamily = encryptionMarker + markerGlue

var reportableSealFormatPattern = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

/* EncryptOptions is what one seal declares beside its plaintext. */
type EncryptOptions struct {
    /* KeyId names the key the value is sealed under; left out, the provider's current key. */
    KeyId string
}

type Cipher interface {
    Encrypt(plaintext string, options EncryptOptions) (string, error)

    EncryptDeterministic(plaintext string, options EncryptOptions) (string, error)

    /* CiphertextCandidates answers the unbound gcm1 candidates, one per active key; a bound column writes gcm2, which none of them matches, so its lookup goes through CiphertextCandidatesFor */
    CiphertextCandidates(plaintext string) ([][]byte, error)

    Decrypt(encoded string) (string, error)
}

/* CipherConfig is empty; it keeps the constructor open to a later option. */
type CipherConfig struct{}

func NewCipher(keys KeyProvider, config CipherConfig) Cipher {
    if true == exception.IsNil(keys) {
        exception.Panic(exception.NewError("cipher key provider is nil", nil, nil))
    }

    return &aes256Cipher{
        keys:            keys,
        materialByKeyId: map[string]*keyMaterial{},
    }
}

type aes256Cipher struct {
    keys KeyProvider

    materialMutex   sync.RWMutex
    materialByKeyId map[string]*keyMaterial
}

/* memoized per key id and checked against the key bytes on every read, since a provider may answer other bytes under one id; never evicted */
type keyMaterial struct {
    key           []byte
    gcm           cipher.AEAD
    nonceKey      []byte
    boundNonceKey []byte
}

func (instance *aes256Cipher) material(keyId string) (*keyMaterial, error) {
    key, keyErr := instance.keys.Key(keyId)
    if nil != keyErr {
        return nil, keyErr
    }

    instance.materialMutex.RLock()
    cached, isCached := instance.materialByKeyId[keyId]
    instance.materialMutex.RUnlock()

    if true == isCached && true == bytes.Equal(cached.key, key) {
        return cached, nil
    }

    gcm, gcmErr := gcmForKey(key, keyId)
    if nil != gcmErr {
        return nil, gcmErr
    }

    built := &keyMaterial{
        key:           bytes.Clone(key),
        gcm:           gcm,
        nonceKey:      nonceSubKey(key, deterministicNonceLabel),
        boundNonceKey: nonceSubKey(key, boundDeterministicNonceLabel),
    }

    instance.materialMutex.Lock()
    instance.materialByKeyId[keyId] = built
    instance.materialMutex.Unlock()

    return built, nil
}

func (instance *aes256Cipher) sealKeyId(options EncryptOptions) string {
    if "" == options.KeyId {
        return instance.keys.CurrentKeyId()
    }

    return options.KeyId
}

func (instance *aes256Cipher) Encrypt(plaintext string, options EncryptOptions) (string, error) {
    if true == instance.isPassThroughCiphertext(plaintext) {
        return plaintext, nil
    }

    return instance.seal(plaintext, instance.sealKeyId(options), false)
}

/* EncryptDeterministic seals the plaintext deterministically under the options' key. A value that is already one of this cipher's seals is converted in place under the key id it carries, never under the options' key, so the call is not a rotation. */
func (instance *aes256Cipher) EncryptDeterministic(plaintext string, options EncryptOptions) (string, error) {
    return instance.sealDeterministic(plaintext, instance.sealKeyId(options))
}

/* a random-nonce seal is converted in place under its own key id; a deterministic one passes through */
func (instance *aes256Cipher) sealDeterministic(plaintext string, keyId string) (string, error) {
    opened, sealed := instance.authenticatedSeal(plaintext)
    if false == sealed {
        return instance.seal(plaintext, keyId, true)
    }

    if true == opened.deterministic {
        return plaintext, nil
    }

    return instance.seal(opened.plaintext, opened.keyId, true)
}

type openedSeal struct {
    plaintext     string
    keyId         string
    deterministic bool
    format        string
}

/* every failure answers "not a seal", so a marker-shaped string is application data */
func (instance *aes256Cipher) authenticatedSeal(value string) (openedSeal, bool) {
    if false == hasEncryptionMarker(value) {
        return openedSeal{}, false
    }

    opened, openErr := instance.openUnboundSeal(value)
    if nil != openErr {
        return openedSeal{}, false
    }

    return opened, true
}

func (instance *aes256Cipher) openUnboundSeal(value string) (openedSeal, error) {
    opened, openErr := instance.openSeal(value)
    if nil != openErr {
        return openedSeal{}, openErr
    }

    return openedSeal{
        plaintext: opened.plaintext,
        keyId:     opened.keyId,
        deterministic: hmac.Equal(
            opened.nonce,
            deterministicNonceFrom(opened.material.nonceKey, opened.plaintext, opened.material.gcm.NonceSize()),
        ),
        format: formatGcmV1,
    }, nil
}

type openedBody struct {
    plaintext      string
    keyId          string
    material       *keyMaterial
    nonce          []byte
    associatedData []byte
}

func (instance *aes256Cipher) openSeal(encoded string) (openedBody, error) {
    return instance.openSealUnder(encoded, nil)
}

/* GCM cannot tell a seal relocated from another binding from a damaged one, so both answer one error */
func (instance *aes256Cipher) openSealUnder(encoded string, binding *sealBinding) (openedBody, error) {
    prefix := markerPrefix
    if nil != binding {
        prefix = boundMarkerPrefix
    }

    keyId, payload, decodeErr := decodeEncrypted(encoded, prefix)
    if nil != decodeErr {
        return openedBody{}, decodeErr
    }

    material, materialErr := instance.material(keyId)
    if nil != materialErr {
        return openedBody{}, materialErr
    }

    var associatedData []byte
    openContext := map[string]any{"keyId": keyId}
    if nil != binding {
        associatedData = sealAssociatedData(formatGcmV2, keyId, binding.label)
        openContext["sealBinding"] = binding.label
    }

    nonce := payload[:material.gcm.NonceSize()]

    plaintext, openErr := material.gcm.Open(nil, nonce, payload[material.gcm.NonceSize():], associatedData)
    if nil != openErr {
        return openedBody{}, exception.NewError("could not decrypt value", openContext, openErr)
    }

    return openedBody{
        plaintext:      string(plaintext),
        keyId:          keyId,
        material:       material,
        nonce:          nonce,
        associatedData: associatedData,
    }, nil
}

func (instance *aes256Cipher) CiphertextCandidates(plaintext string) ([][]byte, error) {
    keyIds := instance.keys.ActiveKeyIds()

    candidates := make([][]byte, 0, len(keyIds))
    for _, keyId := range keyIds {
        candidate, sealErr := instance.seal(plaintext, keyId, true)
        if nil != sealErr {
            return nil, sealErr
        }

        candidates = append(candidates, []byte(candidate))
    }

    return candidates, nil
}

/* Decrypt returns the plaintext of a seal of this cipher and passes an unmarked value through; see the README. */
func (instance *aes256Cipher) Decrypt(encoded string) (string, error) {
    switch sealShapeOf(encoded) {
    case sealShapeNone:
        return encoded, nil
    case sealShapeGcmV2:
        return "", errSealBound()
    case sealShapeUnknown:
        return "", errSealFormatUnknown(encoded)
    }

    opened, openErr := instance.openSeal(encoded)
    if nil != openErr {
        return "", openErr
    }

    return opened.plaintext, nil
}

/* a value is always sealed as data, even a seal: a column an attacker writes and reads back would otherwise decrypt any seal of the compartment */
type valueSealer interface {
    sealValue(plaintext string, deterministic bool) (string, error)

    sealValueWithKeyId(plaintext string, keyId string, deterministic bool) (string, error)

    authenticatedSeal(value string) (openedSeal, bool)
}

func (instance *aes256Cipher) sealValue(plaintext string, deterministic bool) (string, error) {
    return instance.seal(plaintext, instance.keys.CurrentKeyId(), deterministic)
}

func (instance *aes256Cipher) sealValueWithKeyId(plaintext string, keyId string, deterministic bool) (string, error) {
    return instance.seal(plaintext, keyId, deterministic)
}

type sealBinding struct {
    label         string
    refuseUnbound bool
}

type bindingSealer interface {
    sealBoundValue(plaintext string, binding sealBinding, deterministic bool) (string, error)

    sealBoundValueWithKeyId(plaintext string, keyId string, binding sealBinding, deterministic bool) (string, error)

    openStored(stored string, binding sealBinding) (openedSeal, error)

    boundCandidates(plaintext string, binding sealBinding) ([][]byte, error)
}

func (instance *aes256Cipher) sealBoundValue(plaintext string, binding sealBinding, deterministic bool) (string, error) {
    return instance.sealUnder(plaintext, instance.keys.CurrentKeyId(), deterministic, &binding)
}

func (instance *aes256Cipher) sealBoundValueWithKeyId(plaintext string, keyId string, binding sealBinding, deterministic bool) (string, error) {
    return instance.sealUnder(plaintext, keyId, deterministic, &binding)
}

func (instance *aes256Cipher) openStored(stored string, binding sealBinding) (openedSeal, error) {
    shape := sealShapeOf(stored)

    if sealShapeUnknown == shape {
        return openedSeal{}, errSealFormatUnknown(stored)
    }

    if sealShapeGcmV2 != shape && true == binding.refuseUnbound {
        return openedSeal{}, errUnboundValueRefused(binding)
    }

    if sealShapeNone == shape {
        return openedSeal{plaintext: stored}, nil
    }

    if sealShapeGcmV1 == shape {
        return instance.openUnboundSeal(stored)
    }

    opened, openErr := instance.openSealUnder(stored, &binding)
    if nil != openErr {
        return openedSeal{}, openErr
    }

    return openedSeal{
        plaintext:     opened.plaintext,
        keyId:         opened.keyId,
        deterministic: hmac.Equal(opened.nonce, boundDeterministicNonceFrom(opened.material.boundNonceKey, opened.associatedData, opened.plaintext, opened.material.gcm.NonceSize())),
        format:        formatGcmV2,
    }, nil
}

func (instance *aes256Cipher) boundCandidates(plaintext string, binding sealBinding) ([][]byte, error) {
    keyIds := instance.keys.ActiveKeyIds()

    candidates := make([][]byte, 0, len(keyIds))
    for _, keyId := range keyIds {
        candidate, sealErr := instance.sealUnder(plaintext, keyId, true, &binding)
        if nil != sealErr {
            return nil, sealErr
        }

        candidates = append(candidates, []byte(candidate))
    }

    return candidates, nil
}

func sealColumnValue(cipherInstance Cipher, plaintext string, deterministic bool) (string, error) {
    if sealer, isSealer := cipherInstance.(valueSealer); true == isSealer {
        return sealer.sealValue(plaintext, deterministic)
    }

    if true == carriesMarkerFamily(plaintext) {
        sealer, chainErr := unwrapCipherChain(cipherInstance)
        if nil != chainErr {
            return "", chainErr
        }

        if nil == sealer {
            return "", errSealWrittenAsDataThroughForeignCipher()
        }

        return sealer.sealValue(plaintext, deterministic)
    }

    if true == deterministic {
        return cipherInstance.EncryptDeterministic(plaintext, EncryptOptions{})
    }

    return cipherInstance.Encrypt(plaintext, EncryptOptions{})
}

/* no key id in the context: the value is application data and the id it spells is untrusted */
func errSealWrittenAsDataThroughForeignCipher() error {
    return exception.NewError(
        "a column type over a cipher implemented outside this package refuses a value that carries the encryption marker; install the package cipher directly where applications may store such values",
        nil,
        nil,
    )
}

/* deliberately lenient: only a seal under a key in the set passes through, anything else is sealed as data */
func (instance *aes256Cipher) isPassThroughCiphertext(value string) bool {
    if false == hasEncryptionMarker(value) {
        return false
    }

    _, decryptErr := instance.Decrypt(value)

    return nil == decryptErr
}

func (instance *aes256Cipher) seal(plaintext string, keyId string, deterministic bool) (string, error) {
    return instance.sealUnder(plaintext, keyId, deterministic, nil)
}

/* the bound nonce covers the associated data too, or equal values would show equal across bound columns and reuse the nonce */
func (instance *aes256Cipher) sealUnder(plaintext string, keyId string, deterministic bool, binding *sealBinding) (string, error) {
    /* the key id is split off at the colon, so an empty id or one carrying a colon could never be read back */
    if false == keyIdPattern.MatchString(keyId) {
        return "", exception.NewError("encryption key id must match "+keyIdPattern.String(), map[string]any{"keyId": keyId}, nil)
    }

    material, materialErr := instance.material(keyId)
    if nil != materialErr {
        return "", materialErr
    }

    prefix := markerPrefix
    var associatedData []byte
    if nil != binding {
        prefix = boundMarkerPrefix
        associatedData = sealAssociatedData(formatGcmV2, keyId, binding.label)
    }

    var nonce []byte
    if true == deterministic && nil != binding {
        nonce = boundDeterministicNonceFrom(material.boundNonceKey, associatedData, plaintext, material.gcm.NonceSize())
    } else if true == deterministic {
        nonce = deterministicNonceFrom(material.nonceKey, plaintext, material.gcm.NonceSize())
    } else {
        nonce = make([]byte, material.gcm.NonceSize())
        if _, readErr := rand.Read(nonce); nil != readErr {
            return "", exception.NewError("could not generate a nonce", nil, readErr)
        }
    }

    ciphertext := material.gcm.Seal(nonce, nonce, []byte(plaintext), associatedData)

    return prefix + keyId + ":" + base64.RawStdEncoding.EncodeToString(ciphertext), nil
}

const aes256KeyLength = 32

func gcmForKey(key []byte, keyId string) (cipher.AEAD, error) {
    /* aes.NewCipher also takes 16 and 24 bytes, which would seal under AES-128 or AES-192 */
    if aes256KeyLength != len(key) {
        return nil, exception.NewError(
            ErrEncryptionKeyLengthInvalid.Error(),
            map[string]any{"field": "KeyProvider.Key", "keyId": keyId, "length": len(key)},
            ErrEncryptionKeyLengthInvalid,
        )
    }

    block, blockErr := aes.NewCipher(key)
    if nil != blockErr {
        return nil, exception.NewError("invalid encryption key", map[string]any{"keyId": keyId}, blockErr)
    }

    gcm, gcmErr := cipher.NewGCM(block)
    if nil != gcmErr {
        return nil, exception.NewError("could not create gcm", map[string]any{"keyId": keyId}, gcmErr)
    }

    if minNonceSize != gcm.NonceSize() {
        return nil, exception.NewError(
            "unexpected gcm nonce size",
            map[string]any{"keyId": keyId, "nonceSize": gcm.NonceSize()},
            nil,
        )
    }

    return gcm, nil
}

func keyIdOf(encoded string) (string, bool, error) {
    prefix := markerPrefix
    switch sealShapeOf(encoded) {
    case sealShapeNone:
        return "", false, nil
    case sealShapeUnknown:
        return "", false, errSealFormatUnknown(encoded)
    case sealShapeGcmV2:
        prefix = boundMarkerPrefix
    }

    keyId, _, decodeErr := decodeEncrypted(encoded, prefix)
    if nil != decodeErr {
        return "", false, decodeErr
    }

    return keyId, true, nil
}

/* one sub-key per label, so an unbound and a bound nonce never coincide */
func nonceSubKey(key []byte, label string) []byte {
    subKeyMac := hmac.New(sha256.New, key)
    subKeyMac.Write([]byte(label))

    return subKeyMac.Sum(nil)
}

func deterministicNonceFrom(nonceKey []byte, plaintext string, size int) []byte {
    nonceMac := hmac.New(sha256.New, nonceKey)
    nonceMac.Write([]byte(plaintext))

    return nonceMac.Sum(nil)[:size]
}

func boundDeterministicNonceFrom(boundNonceKey []byte, associatedData []byte, plaintext string, size int) []byte {
    nonceMac := hmac.New(sha256.New, boundNonceKey)
    nonceMac.Write(associatedData)
    nonceMac.Write([]byte(markerGlue))
    nonceMac.Write([]byte(plaintext))

    return nonceMac.Sum(nil)[:size]
}

/* none of the four parts carries a NUL, so the split is unique */
func sealAssociatedData(format string, keyId string, label string) []byte {
    return []byte(sealBindingDomain + markerGlue + format + markerGlue + keyId + markerGlue + label)
}

type sealShape int

const (
    sealShapeNone sealShape = iota
    sealShapeGcmV1
    sealShapeGcmV2
    sealShapeUnknown
)

func sealShapeOf(value string) sealShape {
    switch {
    case true == strings.HasPrefix(value, markerPrefix):
        return sealShapeGcmV1
    case true == strings.HasPrefix(value, boundMarkerPrefix):
        return sealShapeGcmV2
    case true == strings.HasPrefix(value, markerFamily):
        return sealShapeUnknown
    default:
        return sealShapeNone
    }
}

func hasEncryptionMarker(value string) bool {
    return strings.HasPrefix(value, markerPrefix)
}

func carriesMarkerFamily(value string) bool {
    return strings.HasPrefix(value, markerFamily)
}

func errSealBound() error {
    return exception.NewError(ErrSealBound.Error(), nil, ErrSealBound)
}

func errUnboundValueRefused(binding sealBinding) error {
    return exception.NewError(ErrUnboundValueRefused.Error(), map[string]any{"sealBinding": binding.label}, ErrUnboundValueRefused)
}

/* the format only when a build could have written it, never the key id or the body */
func errSealFormatUnknown(value string) error {
    var context map[string]any

    remainder := value[len(markerFamily):]
    if glue := strings.Index(remainder, markerGlue); -1 != glue && true == reportableSealFormatPattern.MatchString(remainder[:glue]) {
        context = map[string]any{"format": remainder[:glue]}
    }

    return exception.NewError(ErrSealFormatUnknown.Error(), context, ErrSealFormatUnknown)
}

/* the payload floor is the nonce plus the tag, the seal of the empty string, so a shortfall is damage */
func decodeEncrypted(value string, prefix string) (string, []byte, error) {
    body := value[len(prefix):]

    separator := strings.IndexByte(body, ':')
    if -1 == separator || 0 == separator {
        return "", nil, exception.NewError("encrypted value is malformed", nil, nil)
    }

    keyId := body[:separator]

    /* an id no seal can carry never reaches the KeyProvider or an error context */
    if false == keyIdPattern.MatchString(keyId) {
        return "", nil, exception.NewError("encrypted value is malformed", nil, nil)
    }

    /* strict: a lenient decode would authenticate a spelling the equality lookup never finds */
    payload, decodeErr := base64.RawStdEncoding.Strict().DecodeString(body[separator+1:])
    if nil != decodeErr {
        return "", nil, exception.NewError("encrypted value is not valid base64", map[string]any{"keyId": keyId}, decodeErr)
    }

    if len(payload) < minNonceSize+gcmTagOverhead {
        return "", nil, exception.NewError(
            "encrypted value is too short",
            map[string]any{"keyId": keyId, "payloadBytes": len(payload)},
            nil,
        )
    }

    return keyId, payload, nil
}

var _ Cipher = (*aes256Cipher)(nil)

var _ bindingSealer = (*aes256Cipher)(nil)
