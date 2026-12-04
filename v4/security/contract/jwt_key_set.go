package contract

import (
    "crypto"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* JwtKeyQuery is what a token names of the key it was signed with: its header's kid, "" when absent, and its alg, already one the validator implements. */
type JwtKeyQuery struct {
    KeyId     string
    Algorithm string
}

/* JwtKey is one key of a token: the key id it answers, the algorithm it signs and verifies under, the secret of an HMAC algorithm, and the private and public halves of an asymmetric one. A key answered for verification carries no private half; a public half left out is read from the private one. */
type JwtKey struct {
    KeyId      string
    Algorithm  string
    Secret     []byte
    PrivateKey crypto.Signer
    PublicKey  crypto.PublicKey
}

/* JwtKeySet supplies the keys a token is verified with, under the request's runtime. No key says the token's key is not known and refuses the token; an error says the set could not be asked, and the validator answers it as an infrastructure failure. Several keys are tried in the order answered, each only under the algorithm it names. */
type JwtKeySet interface {
    VerificationKeys(runtimeInstance containercontract.Runtime, query JwtKeyQuery) ([]JwtKey, error)
}

/* JwtSigningKeySource supplies the key new tokens are signed with, under the caller's runtime; an error says the source could not be asked. */
type JwtSigningKeySource interface {
    SigningKey(runtimeInstance containercontract.Runtime) (JwtKey, error)
}
