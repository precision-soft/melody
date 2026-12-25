package security

import (
    "context"
    "errors"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const DeviceClaim = "device_id"

/* ErrAccessTokensNotRevoked is in the chain of an account change, a deletion, a password change or a role taken away, that committed while the token store refused the revocation of the account's tokens past every retry: the change is saved and the tokens are still honoured, so the door answers it as an error an admin acts on. */
var ErrAccessTokensNotRevoked = errors.New("the account change is saved but its access tokens were not revoked")

/* AccessTokensNotRevokedMessage is what a door answers ErrAccessTokensNotRevoked with */
const AccessTokensNotRevokedMessage = "the account change is saved, but its access tokens were not revoked: revoke them before relying on the change"

/* DetachedRuntime answers the runtime a security compensation runs on: its context carries the request's values but not its cancellation, so a client that hangs up cannot stop a revocation or a withdraw, and the store's CallTimeout still bounds each round trip. */
func DetachedRuntime(runtimeInstance melodycontainercontract.Runtime) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context()))
}

type ResolvedTokenStore struct{}

func (instance ResolvedTokenStore) Lookup(
    runtimeInstance melodycontainercontract.Runtime,
    tokenString string,
) (melodysecuritycontract.Claims, bool, error) {
    /* a store nothing registered is a wiring defect: a returned error would read as an outage of the store and answer 503 */
    return TokenStoreMustFromRuntime(runtimeInstance).Lookup(tokenString)
}

func (instance ResolvedTokenStore) RevokeAll(
    _ melodycontainercontract.Runtime,
    _ string,
    _ melodysecuritycontract.RevocationOptions,
) (melodysecuritycontract.RevocationGeneration, error) {
    return melodysecuritycontract.RevocationGeneration{}, melodyexception.NewError("a revocation is raised through the store resolved from the container, not through this adapter", nil, nil)
}

func (instance ResolvedTokenStore) RevocationGeneration(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    options melodysecuritycontract.RevocationOptions,
) (melodysecuritycontract.RevocationGeneration, error) {
    /* a store nothing registered is a wiring defect: a returned error would read as an outage of the store and answer 503 */
    return TokenStoreMustFromRuntime(runtimeInstance).RevocationGeneration(userIdentifier, options)
}

/* TokenStoreFromRuntime binds the store the token firewalls read, redis when wired and the process's own otherwise, both registered under the rueidis module's name */
func TokenStoreFromRuntime(runtimeInstance melodycontainercontract.Runtime) (melodysecurity.BoundTokenStore, error) {
    return melodysecurity.TokenStoreFromRuntime(runtimeInstance, melodyrueidis.ServiceTokenStore)
}

func TokenStoreMustFromRuntime(runtimeInstance melodycontainercontract.Runtime) melodysecurity.BoundTokenStore {
    return melodysecurity.TokenStoreMustFromRuntime(runtimeInstance, melodyrueidis.ServiceTokenStore)
}

var _ melodysecuritycontract.TokenStore = ResolvedTokenStore{}
var _ melodysecuritycontract.RevocationGenerationStore = ResolvedTokenStore{}
