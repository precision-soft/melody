/* Package fakebridge hands encrypttest the fake cipher package encrypt builds, since only encrypt can build a cipher its bound columns accept. */
package fakebridge

/* NewFakeCipher is installed by package encrypt when it is initialised and answers an encrypt.Cipher. */
var NewFakeCipher func() any

/* Install is installed by package encrypt when it is initialised: it installs the tables an encrypt.ModuleConfig names, as the module's RegisterServices does, and answers the restore of the tables it replaced. */
var Install func(config any) func()
