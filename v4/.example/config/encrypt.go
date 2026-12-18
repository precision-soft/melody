package config

import (
    "strings"

    melodyencrypt "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    bun "github.com/uptrace/bun"
)

/* the development key the example encrypts under when APP_ENCRYPT_KEYS names none in development, so a checkout boots without a key of its own, and the rotation's next key .env commits beside it; both are public, so outside development a list holding either refuses the boot */
const (
    encryptDevelopmentKeyId       = "example-2026"
    encryptDevelopmentKey         = "melody-example-cipher-key-32byte"
    encryptDevelopmentRotationKey = "melody-example-cipher-key-2027-x"
)

/* encryptCipherFactory builds the cipher inside Boot, once the configuration is resolved, over the keys APP_ENCRYPT_KEYS names, each written id:key and separated by commas, encrypting under APP_ENCRYPT_CURRENT_KEY; a refused list fails the boot. Every named key decrypts, so a key is retired by adding the next, making it current, re-encrypting with melody:encrypt:database --mode reencrypt --target-key <next>, and only then removing the key it replaced. */
func (instance *Module) encryptCipherFactory(runtimeInstance melodycontainercontract.Runtime) (melodyencrypt.Cipher, error) {
    configuration := melodyconfig.ConfigMustFromRuntime(runtimeInstance)

    currentKeyId, keysById := encryptKeys(
        configuration.MustGet(parameterEncryptKeys).MustString(),
        configuration.MustGet(parameterEncryptCurrentKey).MustString(),
        melodyconfig.EnvironmentDevelopment == configuration.Kernel().Environment(),
    )

    return melodyencrypt.NewCipher(melodyencrypt.NewStaticKeyProvider(melodyencrypt.KeyRing{CurrentKeyId: currentKeyId, Keys: keysById}), melodyencrypt.CipherConfig{}), nil
}

/* encryptKeys reads the key list and the current key id. An entry that is not id:key panics the boot naming the entry's position, and its id only when the separator was found, never the key: without the separator the whole entry may be the key, a bare key or the rotation typo id:k,<key>. A malformed key list is a wiring mistake and a boot that skipped it would fail to decrypt what it encrypted. Without a list, the development key is the one key in development; outside development a blank list or a key .env commits refuses the boot, naming the entry's position. */
func encryptKeys(rawKeyList string, currentKeyId string, development bool) (string, map[string][]byte) {
    if "" == strings.TrimSpace(rawKeyList) {
        if false == development {
            refuseDevelopmentCredential(environmentKeyEncryptKeys, rawKeyList, nil, nil)
        }

        return encryptDevelopmentKeyId, map[string][]byte{encryptDevelopmentKeyId: []byte(encryptDevelopmentKey)}
    }

    keysById := make(map[string][]byte)
    for position, entry := range strings.Split(rawKeyList, ",") {
        keyId, key, found := strings.Cut(strings.TrimSpace(entry), ":")
        if false == found {
            melodyexception.Panic(melodyexception.NewError(
                environmentKeyEncryptKeys+" entry is not written id:key",
                melodyexceptioncontract.Context{"position": position + 1},
                nil,
            ))
        }

        if "" == keyId || "" == key {
            melodyexception.Panic(melodyexception.NewError(
                environmentKeyEncryptKeys+" entry is not written id:key",
                melodyexceptioncontract.Context{"position": position + 1, "keyId": keyId},
                nil,
            ))
        }

        if false == development {
            refuseDevelopmentCredential(
                environmentKeyEncryptKeys,
                key,
                []string{encryptDevelopmentKey, encryptDevelopmentRotationKey},
                melodyexceptioncontract.Context{"position": position + 1, "keyId": keyId},
            )
        }

        if _, duplicated := keysById[keyId]; true == duplicated {
            melodyexception.Panic(melodyexception.NewError(
                environmentKeyEncryptKeys+" names a key id twice",
                melodyexceptioncontract.Context{"position": position + 1, "keyId": keyId},
                nil,
            ))
        }

        keysById[keyId] = []byte(key)
    }

    return currentKeyId, keysById
}

/* encryptDatabaseFactory resolves the shared *bun.DB for the melody:encrypt:database bulk command at its first run, after Boot, so http and worker processes never open the database for it and a boot without a database still registers the command. */
func (instance *Module) encryptDatabaseFactory(runtimeInstance melodycontainercontract.Runtime) (*bun.DB, error) {
    return melodyruntime.FromRuntime[*bun.DB](runtimeInstance, serviceDatabase)
}
