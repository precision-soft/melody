/* Package encrypttest is the encrypt module's test double: an identity cipher for tests and local development only. */
package encrypttest

import (
    "testing"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt/internal/fakebridge"
)

/* NewFakeCipher answers an identity cipher, for tests and local development only; the encrypt module refuses it outside the development environment, see the encrypt README. */
func NewFakeCipher() encrypt.Cipher {
    return fakebridge.NewFakeCipher().(encrypt.Cipher)
}

/* Install installs the ciphers and seal bindings config names for a test that runs no application, as the encrypt module's RegisterServices does, and restores the ones it replaced when the test ends; the tables are process-wide, so a test calling it does not run in parallel with another that reads them. A config the module refuses panics as the module does, and so does a CipherFactory, which only a boot calls. */
func Install(t testing.TB, config encrypt.ModuleConfig) {
    t.Helper()

    restore := fakebridge.Install(config)
    t.Cleanup(restore)
}
