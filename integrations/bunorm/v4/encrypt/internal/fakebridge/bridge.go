/* Package fakebridge hands encrypttest the fake cipher package encrypt builds, since only encrypt can build a cipher its bound columns accept. */
package fakebridge

/* NewFakeCipher is installed by package encrypt when it is initialised and answers an encrypt.Cipher. */
var NewFakeCipher func() any
