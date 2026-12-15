/* Package encrypttest is the encrypt module's test double: an identity cipher for tests and local development only. */
package encrypttest

import (
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt/internal/fakebridge"
)

/* NewFakeCipher answers an identity cipher, for tests and local development only; the encrypt module refuses it outside the development environment, see the encrypt README. */
func NewFakeCipher() encrypt.Cipher {
    return fakebridge.NewFakeCipher().(encrypt.Cipher)
}
